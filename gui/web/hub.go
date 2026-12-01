package web

import (
	"encoding/json"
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
	// subscriberBuffer is how far a connected browser may fall behind before it
	// is cut off and made to reconnect (and replay from history).
	subscriberBuffer = 1024
)

// Hub fans the backend's events out to every connected browser (the web
// stand-in for the Wails runtime's EventsEmit/EventsOn), numbering them so a
// reconnecting browser can ask for what it missed.
type Hub struct {
	mu      sync.Mutex
	nextID  uint64
	history []Event
	subs    map[*subscriber]struct{}
}

type subscriber struct {
	ch chan Event
}

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{subs: map[*subscriber]struct{}{}}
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

// Subscribe registers a listener. replay is every remembered event after
// afterID (pass 0 to get none, i.e. only what happens from now on — a fresh
// page load has no use for history). Call cancel when done.
func (h *Hub) Subscribe(afterID uint64, fresh bool) (replay []Event, ch <-chan Event, cancel func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !fresh {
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
