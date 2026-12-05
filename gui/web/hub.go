package web

import (
	"encoding/json"
	"strings"
	"sync"
)

// Event is one thing the backend told the frontend: a script's "create:log"
// line, its "create:exit" result, and so on.
type Event struct {
	ID   uint64          `json:"-"`
	Name string          `json:"-"`
	Data json.RawMessage `json:"-"`
}

const (
	// historySize is how many recent events are kept so a browser that dropped
	// its connection (a phone that went to sleep) can catch up on reconnect.
	historySize = 5000
	// runLogLines caps the log kept per run for the snapshot, like the
	// frontend's own buffer.
	runLogLines = 4000
	// subscriberBuffer is how far a connected browser may fall behind before it
	// is cut off and made to reconnect (and replay from history).
	subscriberBuffer = 1024
)

// Hub fans the backend's events out to every connected browser (the web
// stand-in for the Wails runtime's EventsEmit/EventsOn), numbering them so a
// reconnecting browser can ask for what it missed.
//
// It also keeps the latest run of each kind for each game (see RunState), built
// from those same events, so a browser that opens the page mid-deploy (the
// phone, while the desktop app started it) is told at once what is running and
// what it printed so far, instead of waiting for the next log line.
type Hub struct {
	mu      sync.Mutex
	nextID  uint64
	history []Event
	subs    map[*subscriber]struct{}
	runs    map[runKey]*RunState
	order   []runKey
}

type runKey struct{ kind, app string }

// RunState is one game's latest run of one kind ("create", "delete",
// "redeploy"), as the "runs:snapshot" event sends it. Exit is nil while the run
// is going. It only lives in memory: after a restart the server knows of no runs.
type RunState struct {
	Kind    string            `json:"kind"`
	AppName string            `json:"appName"`
	Running bool              `json:"running"`
	Lines   []json.RawMessage `json:"lines"`
	Exit    *runExit          `json:"exit,omitempty"`
	Params  json.RawMessage   `json:"params,omitempty"`
}

type runExit struct {
	Code int    `json:"code"`
	Err  string `json:"err,omitempty"`
}

// SnapshotEvent is the name of the event a fresh stream starts with: every run
// the hub knows of, as a JSON array of RunState.
const SnapshotEvent = "runs:snapshot"

type subscriber struct {
	ch chan Event
}

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{subs: map[*subscriber]struct{}{}, runs: map[runKey]*RunState{}}
}

// track folds one published event into the run states. Called with h.mu held.
func (h *Hub) track(name string, data json.RawMessage) {
	if name == "run:start" {
		var start struct {
			Kind    string          `json:"kind"`
			AppName string          `json:"appName"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal(data, &start) != nil || start.AppName == "" {
			return
		}
		run := h.run(start.Kind, start.AppName)
		*run = RunState{Kind: start.Kind, AppName: start.AppName, Running: true, Lines: []json.RawMessage{}, Params: start.Params}
		if start.Kind == "create" {
			h.drop("delete", start.AppName) // a new deploy makes the last teardown's output stale
		}
		return
	}
	kind, what, ok := strings.Cut(name, ":")
	if !ok || (what != "log" && what != "exit") || (kind != "create" && kind != "delete" && kind != "redeploy") {
		return
	}
	var head struct {
		AppName string `json:"appName"`
		Code    int    `json:"code"`
		Err     string `json:"err"`
	}
	if json.Unmarshal(data, &head) != nil || head.AppName == "" {
		return
	}
	run := h.run(kind, head.AppName)
	if what == "log" {
		run.Running = true
		run.Lines = append(run.Lines, data)
		if len(run.Lines) > runLogLines {
			run.Lines = append([]json.RawMessage(nil), run.Lines[len(run.Lines)-runLogLines:]...)
		}
		return
	}
	run.Running = false
	run.Exit = &runExit{Code: head.Code, Err: head.Err}
	// The same history rules as the frontend's panels (deployPanel.ts,
	// teardownPanel.ts): a deploy that worked makes the old teardown's log
	// stale, and a teardown that worked does the same to the deploy's, unless
	// that deploy failed (its log is the only record of why).
	if head.Code == 0 {
		switch kind {
		case "create":
			h.drop("delete", head.AppName)
		case "delete":
			if c, ok := h.runs[runKey{"create", head.AppName}]; !ok || c.Exit == nil || c.Exit.Code == 0 {
				h.drop("create", head.AppName)
			}
		}
	}
}

func (h *Hub) drop(kind, app string) {
	key := runKey{kind, app}
	if _, ok := h.runs[key]; !ok {
		return
	}
	delete(h.runs, key)
	for i, k := range h.order {
		if k == key {
			h.order = append(h.order[:i:i], h.order[i+1:]...)
			break
		}
	}
}

func (h *Hub) run(kind, app string) *RunState {
	key := runKey{kind, app}
	run, ok := h.runs[key]
	if !ok {
		run = &RunState{Kind: kind, AppName: app, Lines: []json.RawMessage{}}
		h.runs[key] = run
		h.order = append(h.order, key)
	}
	return run
}

// snapshot is the "runs:snapshot" event (ID 0: it is not part of the numbered
// history). Called with h.mu held.
func (h *Hub) snapshot() Event {
	runs := make([]*RunState, 0, len(h.order))
	for _, key := range h.order {
		runs = append(runs, h.runs[key])
	}
	data, _ := json.Marshal(runs)
	return Event{Name: SnapshotEvent, Data: data}
}

// Publish records an event and delivers it to every subscriber. It has the
// shape of backend.Options.Emit.
func (h *Hub) Publish(name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	ev := Event{ID: h.nextID, Name: name, Data: data}
	h.track(name, data)
	h.history = append(h.history, ev)
	if len(h.history) > historySize {
		h.history = append([]Event(nil), h.history[len(h.history)-historySize:]...)
	}
	for sub := range h.subs {
		select {
		case sub.ch <- ev:
		default:
			// Too slow: drop it. Its stream ends, and the browser reconnects
			// with its last event id and is replayed what it missed.
			delete(h.subs, sub)
			close(sub.ch)
		}
	}
}

// Subscribe registers a listener. With fresh false, replay is every remembered
// event after afterID. A fresh page load, or a browser whose afterID the hub
// cannot resume from (the server restarted, or it was gone so long that history
// moved on), instead gets one "runs:snapshot" event (see RunState) and then
// only what happens from now on. Taking the snapshot and subscribing happen
// under one lock, so no event falls between them or is counted twice. Call
// cancel when done.
func (h *Hub) Subscribe(afterID uint64, fresh bool) (replay []Event, ch <-chan Event, cancel func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !fresh && (afterID > h.nextID || (len(h.history) > 0 && afterID+1 < h.history[0].ID)) {
		fresh = true
	}
	if fresh {
		replay = []Event{h.snapshot()}
	} else {
		for _, ev := range h.history {
			if ev.ID > afterID {
				replay = append(replay, ev)
			}
		}
	}
	sub := &subscriber{ch: make(chan Event, subscriberBuffer)}
	h.subs[sub] = struct{}{}
	return replay, sub.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[sub]; ok {
			delete(h.subs, sub)
			close(sub.ch)
		}
	}
}
