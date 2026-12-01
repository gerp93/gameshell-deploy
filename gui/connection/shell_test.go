package connection

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gameshell-deploy-gui/settings"
)

// fakeStore is an in-memory settings file.
type fakeStore struct {
	st      settings.Settings
	loadErr error
	saveErr error
	saves   int
}

func (f *fakeStore) load() (settings.Settings, error) { return f.st, f.loadErr }
func (f *fakeStore) save(s settings.Settings) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.st = s
	f.saves++
	return nil
}

type rig struct {
	shell   *Shell
	store   *fakeStore
	check   Result // what a check of any server reports
	probed  []string
	h       http.Handler
	appBase string
}

func newRig(st settings.Settings) *rig {
	r := &rig{store: &fakeStore{st: st}, check: Result{OK: true, CanFrame: true}}
	r.shell = New(Config{
		AppBase: "http://wails.localhost",
		Check: func(_ context.Context, u string) Result {
			r.probed = append(r.probed, u)
			res := r.check
			res.URL = u
			return res
		},
		Load: r.store.load,
		Save: r.store.save,
	})
	r.h = r.shell.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte("bundled:" + req.URL.Path))
	}))
	return r
}

func (r *rig) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

// twoServers is a settings file with two saved servers, the first active.
func twoServers() settings.Settings {
	return settings.Settings{
		Theme:       "neon",
		LastAppName: "g",
		Servers: []settings.Server{
			{ID: "a", Name: "Home", URL: "https://home.example:8101"},
			{ID: "b", Name: "Work", URL: "https://work.example"},
		},
		ActiveScope: "a",
	}
}

func TestDefaultsToThisComputer(t *testing.T) {
	r := newRig(settings.Settings{})
	info := r.shell.Info()
	if !info.Local() || info.Scope != ScopeLocal || len(info.Servers) != 0 || info.Servers == nil {
		t.Errorf("fresh settings gave %+v", info)
	}
	if info.Suggested.URL != DefaultHolocronURL || info.Suggested.ID != "" {
		t.Errorf("the suggestion is offered in the dialog, not saved: %+v", info.Suggested)
	}
	if body := r.do("GET", "/", "").Body.String(); body != "bundled:/" {
		t.Errorf("local scope must serve the bundled UI, got %q", body)
	}
}

func TestNeverTouchesTheNetworkOrSettingsUnlessAsked(t *testing.T) {
	r := newRig(settings.Settings{Theme: "neon"})
	r.do("GET", "/", "")
	r.do("GET", "/index.html", "")
	if len(r.probed) != 0 {
		t.Errorf("a fresh install must not contact any server: %v", r.probed)
	}
	if _, err := r.shell.Select(ScopeLocal); err != nil {
		t.Fatal(err)
	}
	if len(r.store.st.Servers) != 0 || r.store.st.ActiveScope != "" || r.store.st.HolocronURL != "" {
		t.Errorf("choosing this computer must not write a server or address: %+v", r.store.st)
	}
	// Opening the dialog's suggestion is not saving it: only AddServer stores one.
	if _, err := r.shell.Select("holocron"); err == nil {
		t.Error("the suggestion is not a saved server and cannot be selected")
	}
	if len(r.store.st.Servers) != 0 {
		t.Error("nothing is saved unless the user adds a server")
	}
}

func TestAddServerRemembersAndConnects(t *testing.T) {
	r := newRig(settings.Settings{Theme: "neon", LastAppName: "g"})
	info, err := r.shell.AddServer("  Home  lab ", "home.example.ts.net:8101/")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Servers) != 1 || info.Servers[0].Name != "Home lab" || info.Servers[0].URL != "https://home.example.ts.net:8101" {
		t.Fatalf("added server: %+v", info.Servers)
	}
	id := info.Servers[0].ID
	if id == "" || id == ScopeLocal || info.Scope != id || info.Local() {
		t.Errorf("an added server becomes the active scope: %+v", info)
	}
	if r.store.st.ActiveScope != id || r.store.st.Servers[0].ID != id {
		t.Errorf("not stored: %+v", r.store.st)
	}
	if r.store.st.Theme != "neon" || r.store.st.LastAppName != "g" {
		t.Errorf("other settings clobbered: %+v", r.store.st)
	}
	// The next launch sees the same scope and no server is contacted at start-up.
	next := New(Config{Load: r.store.load, Save: r.store.save, Check: func(context.Context, string) Result {
		t.Error("starting the app must not contact a server")
		return Result{}
	}})
	if next.Scope() != id || len(next.Info().Servers) != 1 {
		t.Errorf("next launch: %+v", next.Info())
	}
}

func TestAddServerDefaultNameIsTheHost(t *testing.T) {
	r := newRig(settings.Settings{})
	info, err := r.shell.AddServer("", "https://holocron.taila417da.ts.net:8101")
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Servers[0].Name; got != "holocron.taila417da.ts.net" {
		t.Errorf("default name = %q, want the host name (never a hard-coded one)", got)
	}
	// A second server on the same host gets a different name, not an error.
	info, err = r.shell.AddServer("", "https://holocron.taila417da.ts.net:9000")
	if err != nil || info.Servers[1].Name != "holocron.taila417da.ts.net 2" {
		t.Errorf("second default name: %+v, %v", info.Servers, err)
	}
}

func TestServerListRules(t *testing.T) {
	r := newRig(twoServers())
	bad := []struct{ name, url, why string }{
		{"Home", "https://other.example", "duplicate name"},
		{"  work ", "https://other.example", "duplicate name ignoring case"},
		{"This computer", "https://other.example", "the local scope's name"},
		{"New", "", "no address"},
		{"New", "   ", "blank address"},
		{"New", "ftp://x", "bad scheme"},
		{"New", "https://user:pw@x.example", "credentials in the address"},
		{"New", "https://HOME.example:8101/", "address already saved"},
	}
	for _, c := range bad {
		before := r.store.saves
		if _, err := r.shell.AddServer(c.name, c.url); err == nil {
			t.Errorf("%s: AddServer(%q, %q) should fail", c.why, c.name, c.url)
		}
		if r.store.saves != before || len(r.shell.Info().Servers) != 2 {
			t.Errorf("%s: a rejected server must change nothing", c.why)
		}
	}

	// Rename and re-address; a server may keep its own name and address.
	info, err := r.shell.UpdateServer("a", "Home", "https://home2.example")
	if err != nil || info.Servers[0].URL != "https://home2.example" || info.Servers[0].Name != "Home" {
		t.Errorf("update: %+v, %v", info.Servers, err)
	}
	info, err = r.shell.UpdateServer("b", "Office", "https://work.example")
	if err != nil || info.Servers[1].Name != "Office" || info.Servers[1].ID != "b" {
		t.Errorf("rename keeps the stable id: %+v, %v", info.Servers, err)
	}
	if _, err := r.shell.UpdateServer("b", "Home", "https://work.example"); err == nil {
		t.Error("renaming onto another server's name must fail")
	}
	if _, err := r.shell.UpdateServer("nope", "X", "https://x.example"); err == nil {
		t.Error("editing an unknown server must fail")
	}
	if info.Scope != "a" {
		t.Errorf("editing must not change the active scope: %+v", info)
	}
}

func TestRemoveServerAndActiveScopeFallsBack(t *testing.T) {
	r := newRig(twoServers())
	info, err := r.shell.RemoveServer("b")
	if err != nil || len(info.Servers) != 1 || info.Scope != "a" {
		t.Errorf("removing an inactive server: %+v, %v", info, err)
	}
	info, err = r.shell.RemoveServer("a") // the active one
	if err != nil || len(info.Servers) != 0 || info.Scope != ScopeLocal || !info.Local() {
		t.Errorf("removing the active server must fall back to this computer: %+v, %v", info, err)
	}
	if r.store.st.ActiveScope != "" || len(r.store.st.Servers) != 0 {
		t.Errorf("stored: %+v", r.store.st)
	}
	if body := r.do("GET", "/", "").Body.String(); body != "bundled:/" {
		t.Errorf("after that / is the bundled UI, got %q", body)
	}
	if _, err := r.shell.RemoveServer("a"); err == nil {
		t.Error("removing a server twice must fail")
	}
}

func TestSelectValidates(t *testing.T) {
	st := twoServers()
	st.AllowLocalFallback = true // this computer is a valid choice only while it is allowed
	r := newRig(st)
	if _, err := r.shell.Select("zzz"); err == nil || r.shell.Scope() != "a" {
		t.Error("an unknown scope must be refused and change nothing")
	}
	if info, err := r.shell.Select("b"); err != nil || info.Scope != "b" || r.store.st.ActiveScope != "b" {
		t.Errorf("select b: %+v, %v", info, err)
	}
	if info, err := r.shell.Select(""); err != nil || !info.Local() {
		t.Errorf("an empty scope means this computer: %+v, %v", info, err)
	}
	r.store.saveErr = errors.New("disk full")
	if _, err := r.shell.Select("a"); err == nil || r.shell.Scope() != ScopeLocal {
		t.Error("a failed save must not change the scope in memory")
	}
	if _, err := r.shell.AddServer("N", "https://n.example"); err == nil || len(r.shell.Info().Servers) != 2 {
		t.Error("a failed save must not add the server in memory")
	}
}

func TestBadStoredValuesFallBack(t *testing.T) {
	r := newRig(settings.Settings{
		Servers: []settings.Server{
			{ID: "ok", Name: "Fine", URL: "https://fine.example"},
			{ID: "bad", Name: "Broken", URL: "ftp://nope"},
			{ID: "", Name: "NoID", URL: "https://x.example"},
			{ID: "ok", Name: "Again", URL: "https://again.example"},
			{ID: "dup", Name: "fine", URL: "https://dup.example"},
		},
		ActiveScope: "bad",
	})
	info := r.shell.Info()
	if info.Scope != "ok" || info.LocalAllowed {
		t.Errorf("an active scope that is not a usable server means the first saved one (this computer is hidden): %+v", info)
	}
	allowed := newRig(settings.Settings{
		Servers:            []settings.Server{{ID: "ok", Name: "Fine", URL: "https://fine.example"}},
		ActiveScope:        "bad",
		AllowLocalFallback: true,
	}).shell.Info()
	if !allowed.Local() {
		t.Errorf("with the fallback on, an unusable active scope means this computer: %+v", allowed)
	}
	if len(info.Servers) != 2 || info.Servers[0].Name != "Fine" || info.Servers[1].Name != "fine 2" {
		t.Errorf("unusable entries are dropped and names kept unique: %+v", info.Servers)
	}
	broken := New(Config{Load: func() (settings.Settings, error) { return settings.Settings{}, errors.New("corrupt") }})
	if !broken.Info().Local() {
		t.Error("an unreadable settings file must start on this computer")
	}
	if _, err := broken.AddServer("X", "https://x.example"); err == nil {
		t.Error("an unreadable settings file must not be overwritten")
	}
}

func TestStartPageIsTheBundledUIInEveryScope(t *testing.T) {
	st := twoServers()
	st.AllowLocalFallback = true
	r := newRig(st)
	for _, p := range []string{"/", "/index.html"} {
		w := r.do("GET", p, "")
		if w.Body.String() != "bundled:"+p {
			t.Errorf("%s: the start page is always the bundled UI, got %q", p, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: start page must not be cached", p)
		}
		// It may frame the active server's origin and nothing else.
		if csp := w.Header().Get("Content-Security-Policy"); csp != "frame-src https://home.example:8101" {
			t.Errorf("%s: CSP = %q", p, csp)
		}
	}
	if len(r.probed) != 0 {
		t.Error("serving the page must not contact the server; the page asks for that itself")
	}
	if w := r.do("GET", "/assets/app.js", ""); w.Body.String() != "bundled:/assets/app.js" || w.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("other paths come from the bundle untouched, got %q %q", w.Body.String(), w.Header().Get("Content-Security-Policy"))
	}

	// On this computer the page frames nothing.
	r.shell.Select(ScopeLocal)
	if csp := r.do("GET", "/", "").Header().Get("Content-Security-Policy"); csp != "frame-src 'none'" {
		t.Errorf("this computer: CSP = %q", csp)
	}
	// Following the scope as it changes.
	r.shell.Select("b")
	if csp := r.do("GET", "/", "").Header().Get("Content-Security-Policy"); csp != "frame-src https://work.example" {
		t.Errorf("server b: CSP = %q", csp)
	}
}

func TestShellCheck(t *testing.T) {
	r := newRig(twoServers())
	r.check = Result{OK: false, Error: "It did not answer in time."}
	if res := r.shell.Check(context.Background(), "a"); res.OK || res.Error == "" || res.URL != "https://home.example:8101" {
		t.Errorf("unreachable: %+v", res)
	}
	r.check = Result{OK: true, CanFrame: false, FrameNote: "x"}
	if res := r.shell.Check(context.Background(), "b"); !res.OK || res.CanFrame || res.URL != "https://work.example" {
		t.Errorf("blocked: %+v", res)
	}
	n := len(r.probed)
	if res := r.shell.Check(context.Background(), "gone"); res.OK || res.Error == "" || len(r.probed) != n {
		t.Errorf("an unknown server is refused without contacting anything: %+v", res)
	}
	if res := r.shell.Check(context.Background(), ScopeLocal); res.OK || len(r.probed) != n {
		t.Errorf("this computer is never checked: %+v", res)
	}
}

// Check against real HTTP servers: reachable and framable, reachable but
// forbidding framing, down, and unreachable.
func TestCheckOverRealHTTP(t *testing.T) {
	var headers map[string]string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	shell := "http://wails.localhost"

	headers = map[string]string{}
	if res := Check(context.Background(), srv.URL, shell); !res.OK || !res.CanFrame {
		t.Errorf("plain server: %+v", res)
	}
	headers = map[string]string{"X-Frame-Options": "DENY", "Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'"}
	res := Check(context.Background(), srv.URL, shell)
	if !res.OK || res.CanFrame || !strings.Contains(res.FrameNote, "frame-ancestors") {
		t.Errorf("v0.1.36-style headers: %+v", res)
	}
	headers = map[string]string{"Content-Security-Policy": "default-src 'self'; frame-ancestors http://wails.localhost wails://wails"}
	if res := Check(context.Background(), srv.URL, shell); !res.OK || !res.CanFrame {
		t.Errorf("desktop app allowed: %+v", res)
	}
	status, headers = 403, map[string]string{"X-Frame-Options": "DENY"}
	if res := Check(context.Background(), srv.URL, shell); !res.OK || res.CanFrame {
		t.Errorf("a refusal still answers, and its headers count: %+v", res)
	}
	status = 502
	if res := Check(context.Background(), srv.URL, shell); res.OK || !strings.Contains(res.Error, "502") {
		t.Errorf("502: %+v", res)
	}
	srv.Close()
	if res := Check(context.Background(), srv.URL, shell); res.OK || res.Error == "" {
		t.Errorf("closed: %+v", res)
	}
}
