package reaper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeToken is a made-up value, only ever used to check it never leaks.
const fakeToken = "dop_v1_FAKE0000000000000000000000000000"

var testNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) string { return testNow.Add(-d).Format(time.RFC3339) }

// fakeCloud is an in-memory account. Calls are recorded in order.
type fakeCloud struct {
	mu       sync.Mutex
	droplets []Droplet
	volumes  []Volume
	ips      []ReservedIP

	calls []string

	listErr      map[string]error // "droplets" | "volumes" | "ips"
	deleteErr    map[string]error // "droplet:ID" | "volume:ID" | "ip:IP"
	lingerPolls  int              // list calls after a delete that still show the droplet
	lingerLeft   map[string]int
	block        chan struct{} // when set, ListDroplets waits for it
	blockStarted chan struct{}
}

func newFake() *fakeCloud {
	return &fakeCloud{listErr: map[string]error{}, deleteErr: map[string]error{}, lingerLeft: map[string]int{}}
}

func (f *fakeCloud) record(s string) { f.calls = append(f.calls, s) }

func (f *fakeCloud) deletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "delete ") || strings.HasPrefix(c, "release ") {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeCloud) ListDroplets(ctx context.Context) ([]Droplet, error) {
	if f.block != nil {
		close(f.blockStarted)
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list droplets")
	if err := f.listErr["droplets"]; err != nil {
		return nil, err
	}
	out := append([]Droplet{}, f.droplets...)
	for id, left := range f.lingerLeft {
		if left > 0 {
			f.lingerLeft[id]--
			out = append(out, Droplet{ID: id, Name: "lingering", CreatedAt: ago(10 * time.Hour)})
		}
	}
	return out, nil
}

func (f *fakeCloud) ListVolumes(ctx context.Context) ([]Volume, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list volumes")
	if err := f.listErr["volumes"]; err != nil {
		return nil, err
	}
	return append([]Volume{}, f.volumes...), nil
}

func (f *fakeCloud) ListReservedIPs(ctx context.Context) ([]ReservedIP, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list ips")
	if err := f.listErr["ips"]; err != nil {
		return nil, err
	}
	return append([]ReservedIP{}, f.ips...), nil
}

func (f *fakeCloud) DeleteDroplet(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("delete droplet " + id)
	if err := f.deleteErr["droplet:"+id]; err != nil {
		return err
	}
	var rest []Droplet
	for _, d := range f.droplets {
		if d.ID != id {
			rest = append(rest, d)
		}
	}
	f.droplets = rest
	f.lingerLeft[id] = f.lingerPolls
	// A real droplet delete detaches its volumes and unassigns its IPs.
	for i := range f.volumes {
		var keep []string
		for _, did := range f.volumes[i].DropletIDs {
			if did != id {
				keep = append(keep, did)
			}
		}
		f.volumes[i].DropletIDs = keep
	}
	for i := range f.ips {
		if f.ips[i].DropletID == id {
			f.ips[i].DropletID = ""
		}
	}
	return nil
}

func (f *fakeCloud) DeleteVolume(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("delete volume " + id)
	if err := f.deleteErr["volume:"+id]; err != nil {
		return err
	}
	var rest []Volume
	for _, v := range f.volumes {
		if v.ID != id {
			rest = append(rest, v)
		}
	}
	f.volumes = rest
	return nil
}

func (f *fakeCloud) ReleaseReservedIP(ctx context.Context, ip string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("release ip " + ip)
	if err := f.deleteErr["ip:"+ip]; err != nil {
		return err
	}
	var rest []ReservedIP
	for _, r := range f.ips {
		if r.IP != ip {
			rest = append(rest, r)
		}
	}
	f.ips = rest
	return nil
}

// account: droplet 1 is old (with volume v1 and IP 1.1.1.1), droplet 2 is
// fresh (with volume v2 and IP 2.2.2.2), plus an old unattached volume and IP
// that must never be touched.
func account() *fakeCloud {
	f := newFake()
	f.droplets = []Droplet{
		{ID: "1", Name: "game-database", Region: "nyc3", CreatedAt: ago(4 * time.Hour)},
		{ID: "2", Name: "fresh", Region: "nyc3", CreatedAt: ago(10 * time.Minute)},
	}
	f.volumes = []Volume{
		{ID: "v1", Name: "vol-old", Region: "nyc3", CreatedAt: ago(5 * time.Hour), DropletIDs: []string{"1"}},
		{ID: "v2", Name: "vol-fresh", Region: "nyc3", CreatedAt: ago(5 * time.Minute), DropletIDs: []string{"2"}},
		{ID: "v3", Name: "vol-orphan", Region: "nyc3", CreatedAt: ago(48 * time.Hour)},
	}
	f.ips = []ReservedIP{
		{IP: "1.1.1.1", Region: "nyc3", DropletID: "1"},
		{IP: "2.2.2.2", Region: "nyc3", DropletID: "2"},
		{IP: "3.3.3.3", Region: "nyc3"},
	}
	return f
}

type harness struct {
	r      *Reaper
	cloud  *fakeCloud
	logBuf *bytes.Buffer
	dir    string
}

func newHarness(t *testing.T, mode Mode, f *fakeCloud) *harness {
	t.Helper()
	dir := t.TempDir()
	buf := &bytes.Buffer{}
	lg := log.New(buf, "", 0)
	env := map[string]string{EnvToken: fakeToken}
	r := New(Options{
		Config:      Config{Mode: mode, Interval: time.Hour, MaxAge: 3 * time.Hour},
		Cloud:       f,
		Sink:        &Sink{Dir: dir, Logger: lg},
		Logger:      lg,
		LookupEnv:   func(k string) string { return env[k] },
		Now:         func() time.Time { return testNow },
		PollEvery:   time.Millisecond,
		GoneTimeout: 200 * time.Millisecond,
	})
	return &harness{r: r, cloud: f, logBuf: buf, dir: dir}
}

func (h *harness) pass(t *testing.T) *PassResult {
	t.Helper()
	if err := h.r.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h.r.Status().LastPass
}

func outcomes(p *PassResult) map[string]string {
	m := map[string]string{}
	for _, e := range p.Entries {
		m[e.Type+":"+e.ID] = e.Outcome
	}
	return m
}

func TestConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	cfg, warns := ConfigFromEnv(env(nil))
	if cfg.Mode != ModeReport || cfg.Interval != 15*time.Minute || cfg.MaxAge != 3*time.Hour || len(warns) != 0 {
		t.Errorf("defaults = %+v %v", cfg, warns)
	}
	cfg, _ = ConfigFromEnv(env(map[string]string{EnvMode: "delete", EnvInterval: "20m", EnvMaxAge: "6h"}))
	if cfg.Mode != ModeDelete || cfg.Interval != 20*time.Minute || cfg.MaxAge != 6*time.Hour {
		t.Errorf("explicit = %+v", cfg)
	}
	cfg, _ = ConfigFromEnv(env(map[string]string{EnvMode: " OFF "}))
	if cfg.Mode != ModeOff {
		t.Errorf("off = %+v", cfg)
	}
	cfg, warns = ConfigFromEnv(env(map[string]string{EnvMode: "nuke"}))
	if cfg.Mode != ModeReport || len(warns) != 1 {
		t.Errorf("unknown mode = %+v %v", cfg, warns)
	}
	// Below the bounds, or not a duration, is a typo: the default, never a
	// shorter limit.
	for _, bad := range []string{"1m", "29m", "0", "-3h", "3", "soon"} {
		cfg, warns = ConfigFromEnv(env(map[string]string{EnvMaxAge: bad}))
		if cfg.MaxAge != DefaultMaxAge || len(warns) != 1 {
			t.Errorf("max age %q = %v %v", bad, cfg.MaxAge, warns)
		}
	}
	for _, bad := range []string{"1m", "4m59s", "x"} {
		cfg, warns = ConfigFromEnv(env(map[string]string{EnvInterval: bad}))
		if cfg.Interval != DefaultInterval || len(warns) != 1 {
			t.Errorf("interval %q = %v %v", bad, cfg.Interval, warns)
		}
	}
	// Exactly at the bounds is allowed.
	cfg, warns = ConfigFromEnv(env(map[string]string{EnvMaxAge: "30m", EnvInterval: "5m"}))
	if cfg.MaxAge != 30*time.Minute || cfg.Interval != 5*time.Minute || len(warns) != 0 {
		t.Errorf("at bounds = %+v %v", cfg, warns)
	}
}

func TestBuildPlanSelectsByAge(t *testing.T) {
	droplets := []Droplet{
		{ID: "1", Name: "old", CreatedAt: ago(3*time.Hour + time.Second)},
		{ID: "2", Name: "exactly", CreatedAt: ago(3 * time.Hour)},
		{ID: "3", Name: "young", CreatedAt: ago(time.Hour)},
		{ID: "4", Name: "garbled", CreatedAt: "yesterday-ish"},
		{ID: "5", Name: "empty", CreatedAt: ""},
	}
	plan := BuildPlan(testNow, 3*time.Hour, droplets, nil, nil)
	if len(plan.Droplets) != 1 || plan.Droplets[0].Droplet.ID != "1" {
		t.Fatalf("selected = %+v", plan.Droplets)
	}
	if got := plan.Droplets[0].Droplet.Age; got != 3*time.Hour+time.Second {
		t.Errorf("age = %v", got)
	}
	if len(plan.Skipped) != 2 || plan.Skipped[0].Item.ID != "4" || plan.Skipped[1].Item.ID != "5" {
		t.Errorf("skipped = %+v", plan.Skipped)
	}
}

func TestBuildPlanAttachedOnly(t *testing.T) {
	f := account()
	// v4 is attached to the old droplet and to a fresh one: still in use.
	f.volumes = append(f.volumes, Volume{ID: "v4", Name: "shared", CreatedAt: ago(time.Hour), DropletIDs: []string{"1", "2"}})
	// 4.4.4.4 is assigned to an old droplet whose created_at is garbled.
	f.droplets = append(f.droplets, Droplet{ID: "9", Name: "garbled", CreatedAt: "??"})
	f.ips = append(f.ips, ReservedIP{IP: "4.4.4.4", DropletID: "9"})

	plan := BuildPlan(testNow, 3*time.Hour, f.droplets, f.volumes, f.ips)
	if len(plan.Droplets) != 1 {
		t.Fatalf("droplets = %+v", plan.Droplets)
	}
	dp := plan.Droplets[0]
	if len(dp.Volumes) != 1 || dp.Volumes[0].ID != "v1" {
		t.Errorf("volumes = %+v (only v1 is attached to the reaped droplet alone)", dp.Volumes)
	}
	if dp.Volumes[0].Age != 5*time.Hour || dp.Volumes[0].DropletID != "1" {
		t.Errorf("volume item = %+v", dp.Volumes[0])
	}
	if len(dp.IPs) != 1 || dp.IPs[0].ID != "1.1.1.1" {
		t.Errorf("ips = %+v (2.2.2.2, 3.3.3.3 and 4.4.4.4 must not be planned)", dp.IPs)
	}
	var sharedSkipped bool
	for _, s := range plan.Skipped {
		if s.Item.ID == "v4" {
			sharedSkipped = true
		}
	}
	if !sharedSkipped {
		t.Errorf("shared volume should be reported as skipped: %+v", plan.Skipped)
	}
}

func TestReportModeDeletesNothing(t *testing.T) {
	h := newHarness(t, ModeReport, account())
	p := h.pass(t)
	if d := h.cloud.deletes(); len(d) != 0 {
		t.Fatalf("report mode made delete calls: %v", d)
	}
	got := outcomes(p)
	for _, key := range []string{"droplet:1", "volume:v1", "reserved_ip:1.1.1.1"} {
		if got[key] != OutcomeWouldDelete {
			t.Errorf("%s = %q, want would-delete", key, got[key])
		}
	}
	for _, key := range []string{"droplet:2", "volume:v2", "volume:v3", "reserved_ip:2.2.2.2", "reserved_ip:3.3.3.3"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s must not appear in the report", key)
		}
	}
	if !strings.Contains(p.Summary, "report only") {
		t.Errorf("summary = %q", p.Summary)
	}
}

func TestDeleteModeOrderAndScope(t *testing.T) {
	h := newHarness(t, ModeDelete, account())
	p := h.pass(t)
	want := []string{"delete droplet 1", "delete volume v1", "release ip 1.1.1.1"}
	got := h.cloud.deletes()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("delete calls = %v, want %v", got, want)
	}
	// The droplet must be confirmed gone (a listing without it) before the
	// volume is touched.
	var sawGone bool
	for _, c := range h.cloud.calls {
		if c == "list droplets" {
			sawGone = true
		}
		if c == "delete volume v1" && !sawGone {
			t.Error("volume deleted before the droplet was confirmed gone")
		}
	}
	for key, out := range outcomes(p) {
		if out != OutcomeDeleted {
			t.Errorf("%s = %q", key, out)
		}
	}
	if len(h.cloud.volumes) != 2 || len(h.cloud.ips) != 2 || len(h.cloud.droplets) != 1 {
		t.Errorf("account after = %d droplets %d volumes %d ips", len(h.cloud.droplets), len(h.cloud.volumes), len(h.cloud.ips))
	}
}

func TestWaitsUntilDropletGone(t *testing.T) {
	f := account()
	f.lingerPolls = 3
	h := newHarness(t, ModeDelete, f)
	p := h.pass(t)
	if got := outcomes(p)["volume:v1"]; got != OutcomeDeleted {
		t.Errorf("volume = %q", got)
	}
	var lists int
	for _, c := range f.calls {
		if c == "list droplets" {
			lists++
		}
	}
	if lists < 4 { // the pass's own listing plus the polls
		t.Errorf("only %d droplet listings, expected polling", lists)
	}
}

func TestDropletNeverGoneLeavesVolumesAlone(t *testing.T) {
	f := account()
	f.lingerPolls = 1 << 30
	h := newHarness(t, ModeDelete, f)
	p := h.pass(t)
	for _, c := range f.deletes() {
		if strings.HasPrefix(c, "delete volume") || strings.HasPrefix(c, "release") {
			t.Errorf("touched a child although the droplet was still listed: %s", c)
		}
	}
	got := outcomes(p)
	if got["droplet:1"] != OutcomeDeleted || got["volume:v1"] != OutcomeFailed || got["reserved_ip:1.1.1.1"] != OutcomeFailed {
		t.Errorf("outcomes = %v", got)
	}
}

func TestStillAttachedOrReassignedIsLeftAlone(t *testing.T) {
	f := account()
	h := newHarness(t, ModeDelete, f)
	// Between plan and cleanup the volume got re-attached elsewhere and the IP
	// was reassigned to another droplet. Simulate by a hook on droplet delete.
	hook := &hookCloud{fakeCloud: f, after: func() {
		f.volumes[0].DropletIDs = []string{"2"}
		f.ips[0].DropletID = "2"
	}}
	h.r.opts.Cloud = hook
	p := h.pass(t)
	got := outcomes(p)
	if got["volume:v1"] != OutcomeSkipped || got["reserved_ip:1.1.1.1"] != OutcomeSkipped {
		t.Errorf("outcomes = %v", got)
	}
	for _, c := range f.deletes() {
		if strings.HasPrefix(c, "delete volume") || strings.HasPrefix(c, "release") {
			t.Errorf("unexpected %s", c)
		}
	}
}

type hookCloud struct {
	*fakeCloud
	after func()
}

func (h *hookCloud) DeleteDroplet(ctx context.Context, id string) error {
	err := h.fakeCloud.DeleteDroplet(ctx, id)
	h.fakeCloud.mu.Lock()
	h.after()
	h.fakeCloud.mu.Unlock()
	return err
}

func TestCapDeletesNothing(t *testing.T) {
	for _, mode := range []Mode{ModeDelete, ModeReport} {
		f := newFake()
		for i := 0; i < MaxDropletsPerPass+1; i++ {
			f.droplets = append(f.droplets, Droplet{ID: fmt.Sprint(100 + i), Name: "d", CreatedAt: ago(9 * time.Hour)})
		}
		h := newHarness(t, mode, f)
		p := h.pass(t)
		if d := f.deletes(); len(d) != 0 {
			t.Errorf("%s: cap hit but deleted %v", mode, d)
		}
		if !strings.Contains(p.Summary, "cap hit") {
			t.Errorf("%s: summary = %q", mode, p.Summary)
		}
		if !strings.Contains(h.logBuf.String(), "WARNING: cap hit") {
			t.Errorf("%s: cap not logged loudly:\n%s", mode, h.logBuf.String())
		}
	}
	// Exactly at the cap is fine.
	f := newFake()
	for i := 0; i < MaxDropletsPerPass; i++ {
		f.droplets = append(f.droplets, Droplet{ID: fmt.Sprint(100 + i), Name: "d", CreatedAt: ago(9 * time.Hour)})
	}
	h := newHarness(t, ModeDelete, f)
	h.pass(t)
	if n := len(f.deletes()); n != MaxDropletsPerPass {
		t.Errorf("at the cap deleted %d", n)
	}
}

func TestPartialFailures(t *testing.T) {
	f := newFake()
	f.droplets = []Droplet{
		{ID: "1", Name: "a", CreatedAt: ago(5 * time.Hour)},
		{ID: "2", Name: "b", CreatedAt: ago(5 * time.Hour)},
	}
	f.volumes = []Volume{
		{ID: "v1", Name: "va", DropletIDs: []string{"1"}},
		{ID: "v2", Name: "vb", DropletIDs: []string{"2"}},
	}
	f.ips = []ReservedIP{
		{IP: "1.1.1.1", DropletID: "1"},
		{IP: "2.2.2.2", DropletID: "2"},
	}
	f.deleteErr["droplet:1"] = errors.New("api said no")
	f.deleteErr["volume:v2"] = errors.New("volume busy")
	h := newHarness(t, ModeDelete, f)
	p := h.pass(t)
	got := outcomes(p)
	want := map[string]string{
		"droplet:1": OutcomeFailed, "volume:v1": OutcomeSkipped, "reserved_ip:1.1.1.1": OutcomeSkipped,
		"droplet:2": OutcomeDeleted, "volume:v2": OutcomeFailed, "reserved_ip:2.2.2.2": OutcomeDeleted,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for _, c := range f.deletes() {
		if c == "delete volume v1" || c == "release ip 1.1.1.1" {
			t.Errorf("children of the droplet that failed to delete were touched: %s", c)
		}
	}
	if !strings.Contains(p.Summary, "1 of 2") {
		t.Errorf("summary = %q", p.Summary)
	}
}

func TestListFailureAbortsWithoutDeleting(t *testing.T) {
	for _, which := range []string{"droplets", "volumes", "ips"} {
		f := account()
		f.listErr[which] = errors.New("503 from the API")
		h := newHarness(t, ModeDelete, f)
		p := h.pass(t)
		if d := f.deletes(); len(d) != 0 {
			t.Errorf("%s listing failed but deleted %v", which, d)
		}
		if !strings.Contains(p.Summary, "aborted") {
			t.Errorf("%s: summary = %q", which, p.Summary)
		}
		if len(p.Entries) != 1 || p.Entries[0].Outcome != OutcomeFailed {
			t.Errorf("%s: entries = %+v", which, p.Entries)
		}
	}
}

func TestMissingTokenSkipsPass(t *testing.T) {
	f := account()
	h := newHarness(t, ModeDelete, f)
	h.r.opts.LookupEnv = func(string) string { return "" }
	p := h.pass(t)
	if len(f.calls) != 0 {
		t.Errorf("made cloud calls without a token: %v", f.calls)
	}
	if !strings.Contains(p.Summary, EnvToken) || h.r.Status().TokenPresent {
		t.Errorf("summary = %q", p.Summary)
	}
}

func TestOffRunsNothing(t *testing.T) {
	f := account()
	h := newHarness(t, ModeOff, f)
	if err := h.r.RunNow(context.Background()); !errors.Is(err, ErrOff) {
		t.Errorf("RunNow = %v", err)
	}
	h.r.opts.StartDelay = time.Millisecond
	done := make(chan struct{})
	go func() { h.r.Start(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start did not return in off mode")
	}
	time.Sleep(20 * time.Millisecond)
	if len(f.calls) != 0 {
		t.Errorf("off mode called the cloud: %v", f.calls)
	}
}

func TestNeverTwoPassesAtOnce(t *testing.T) {
	f := account()
	f.block = make(chan struct{})
	f.blockStarted = make(chan struct{})
	h := newHarness(t, ModeReport, f)
	done := make(chan error, 1)
	go func() { done <- h.r.Pass(context.Background()) }()
	<-f.blockStarted
	if !h.r.Status().Running {
		t.Error("status should say a pass is running")
	}
	if err := h.r.RunNow(context.Background()); !errors.Is(err, ErrBusy) {
		t.Errorf("second pass = %v, want ErrBusy", err)
	}
	close(f.block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if h.r.Status().Running {
		t.Error("still running after the pass")
	}
}

func TestStartRunsAfterDelayThenEveryInterval(t *testing.T) {
	f := newFake()
	h := newHarness(t, ModeReport, f)
	h.r.opts.StartDelay = 10 * time.Millisecond
	h.r.opts.Config.Interval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.r.Start(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		n := 0
		for _, c := range f.calls {
			if c == "list droplets" {
				n++
			}
		}
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected repeated passes, got %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if st := h.r.Status(); st.LastRun == "" || st.NextRun == "" {
		t.Errorf("status = %+v", st)
	}
}

// Nothing that reaches a log line, the log file or the status may contain the
// token, even when a failing call's error text echoes it.
func TestTokenNeverLogged(t *testing.T) {
	f := account()
	f.deleteErr["droplet:1"] = fmt.Errorf("401 unauthorized for token %s", fakeToken)
	h := newHarness(t, ModeDelete, f)
	h.pass(t)
	f.listErr["droplets"] = fmt.Errorf("Authorization: Bearer %s", fakeToken)
	h.pass(t)

	file, err := os.ReadFile(filepath.Join(h.dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	status, _ := json.Marshal(h.r.Status())
	for name, text := range map[string]string{"log file": string(file), "process log": h.logBuf.String(), "status": string(status)} {
		if strings.Contains(text, fakeToken) {
			t.Errorf("%s contains the token:\n%s", name, text)
		}
		if text == "" {
			t.Errorf("%s is empty", name)
		}
	}
	if !strings.Contains(string(file), "[redacted]") {
		t.Errorf("expected the echoed token to be replaced:\n%s", file)
	}
}

func TestLogLineFields(t *testing.T) {
	h := newHarness(t, ModeReport, account())
	h.pass(t)
	raw, err := os.ReadFile(filepath.Join(h.dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %d: %s", len(lines), raw)
	}
	var e Entry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	want := Entry{Time: testNow.Format(time.RFC3339), Mode: "report", Type: "droplet", Name: "game-database", ID: "1", Age: "4h00m", Region: "nyc3", Outcome: "would-delete", App: "unknown", Note: "no backup: unknown app"}
	if e != want {
		t.Errorf("entry = %+v, want %+v", e, want)
	}
	if !strings.Contains(h.logBuf.String(), `reaper: {"time"`) {
		t.Errorf("process log lacks the JSON line:\n%s", h.logBuf.String())
	}
	st := h.r.Status()
	if len(st.Recent) != 3 || st.Recent[0].Type != "reserved_ip" {
		t.Errorf("recent = %+v (newest first)", st.Recent)
	}
}

func TestSinkRotation(t *testing.T) {
	dir := t.TempDir()
	s := &Sink{Dir: dir, MaxBytes: 300}
	for i := 0; i < 20; i++ {
		s.Write(Entry{Time: testNow.Format(time.RFC3339), Mode: "report", Type: "droplet", ID: fmt.Sprint(i), Outcome: OutcomeWouldDelete})
	}
	files, _ := filepath.Glob(filepath.Join(dir, FileName+"*"))
	if len(files) != keptRotations+1 {
		t.Fatalf("files = %v", files)
	}
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() > 300 {
			t.Errorf("%s is %d bytes", f, fi.Size())
		}
	}
	recent := s.Recent(100)
	if len(recent) == 0 || recent[0].ID != "19" {
		t.Errorf("recent[0] = %+v", recent)
	}
	if got := s.Recent(2); len(got) != 2 || got[1].ID != "18" {
		t.Errorf("Recent(2) = %+v", got)
	}
}

func TestSinkWithoutDir(t *testing.T) {
	s := &Sink{}
	s.Write(Entry{Time: "t"})
	if s.Recent(5) != nil {
		t.Error("no dir, no entries")
	}
}

func logNew(w io.Writer) *log.Logger { return log.New(w, "", 0) }
