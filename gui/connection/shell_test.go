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
	probe   error
	probed  []string
	opened  []string
	changed int
	h       http.Handler
	appBase string
}

func newRig(st settings.Settings) *rig {
	r := &rig{store: &fakeStore{st: st}}
	r.shell = New(Config{
		AppBase:      "http://wails.localhost",
		OpenExternal: func(u string) { r.opened = append(r.opened, u) },
		OnChange:     func() { r.changed++ },
		Probe: func(_ context.Context, u string) error {
			r.probed = append(r.probed, u)
			return r.probe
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
	next := New(Config{Load: r.store.load, Save: r.store.save, Probe: func(context.Context, string) error {
		t.Error("starting the app must not contact a server")
		return nil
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
	r := newRig(twoServers())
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
	if !info.Local() {
		t.Errorf("an active scope that is not a usable server means this computer: %+v", info)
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

func TestServerScopeServesConnectingPage(t *testing.T) {
	r := newRig(twoServers())
	for _, p := range []string{"/", "/index.html"} {
		w := r.do("GET", p, "")
		if !strings.Contains(w.Body.String(), "Connecting to the deploy server ") || !strings.Contains(w.Body.String(), `"name":"Home"`) {
			t.Errorf("%s: want the connecting page for Home, got %q", p, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: start page must not be cached", p)
		}
	}
	if len(r.probed) != 0 {
		t.Error("serving the page must not contact the server; the page's own probe does")
	}
	if body := r.do("GET", "/assets/app.js", "").Body.String(); body != "bundled:/assets/app.js" {
		t.Errorf("other paths still come from the bundle, got %q", body)
	}
}

func TestProbeEndpoint(t *testing.T) {
	r := newRig(twoServers())

	r.probe = errors.New("It did not answer in time.")
	w := r.do("POST", "/__holocron/probe", "{}")
	if !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "did not answer in time") {
		t.Errorf("unreachable: %s", w.Body)
	}
	if r.shell.RemoteActive() {
		t.Error("an unreachable server must not mark the window as on the remote page")
	}

	r.probe = nil
	w = r.do("POST", "/__holocron/probe", "{}")
	if !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), "https://home.example:8101") {
		t.Errorf("reachable: %s", w.Body)
	}
	if !r.shell.RemoteActive() {
		t.Error("a successful probe should mark the window as heading for the remote page")
	}
	if last := r.probed[len(r.probed)-1]; last != "https://home.example:8101" {
		t.Errorf("probed %q, want the active server only", last)
	}

	if got := r.do("GET", "/__holocron/probe", "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("GET probe = %d", got)
	}
	// Serving the start page again (reconnect, switch) clears the remote mark.
	r.do("GET", "/", "")
	if r.shell.RemoteActive() {
		t.Error("the start page should clear the remote mark")
	}

	// On this computer there is nothing to probe.
	local := newRig(settings.Settings{})
	if w := local.do("POST", "/__holocron/probe", "{}"); w.Code != http.StatusConflict || len(local.probed) != 0 {
		t.Errorf("probe while local: %d, probed %v", w.Code, local.probed)
	}
}

func TestScopeEndpointSwitches(t *testing.T) {
	r := newRig(twoServers())
	if w := r.do("POST", "/__holocron/scope", `{"scope":"local"}`); w.Code != 200 {
		t.Fatalf("scope local: %d %s", w.Code, w.Body)
	}
	if !r.shell.Info().Local() || r.store.st.ActiveScope != "" {
		t.Error("the connecting page's button must switch to this computer and remember it")
	}
	if body := r.do("GET", "/", "").Body.String(); body != "bundled:/" {
		t.Errorf("after switching back / is the bundled UI, got %q", body)
	}
	if w := r.do("POST", "/__holocron/scope", `{"scope":"b"}`); w.Code != 200 || r.shell.Scope() != "b" {
		t.Errorf("scope b: %d %s", w.Code, w.Body)
	}
	if w := r.do("POST", "/__holocron/scope", `{"scope":"gone"}`); w.Code != http.StatusBadRequest || r.shell.Scope() != "b" {
		t.Errorf("unknown scope: %d %s", w.Code, w.Body)
	}
	if r.changed != 2 {
		t.Errorf("the menu must be told about each change, got %d", r.changed)
	}
	if got := r.do("GET", "/__holocron/scope", "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("GET scope = %d", got)
	}
}

func TestURLEndpointEditsTheActiveServer(t *testing.T) {
	r := newRig(twoServers())
	w := r.do("POST", "/__holocron/url", `{"url":"https://other.example:1234/"}`)
	info := r.shell.Info()
	if w.Code != 200 || info.Servers[0].URL != "https://other.example:1234" || info.Servers[0].Name != "Home" || info.Servers[1].URL != "https://work.example" {
		t.Errorf("url: %d %s %+v", w.Code, w.Body, info.Servers)
	}
	w = r.do("POST", "/__holocron/url", `{"url":"gopher://x"}`)
	if w.Code != http.StatusBadRequest || r.shell.Info().Servers[0].URL != "https://other.example:1234" {
		t.Errorf("bad address: %d %s", w.Code, w.Body)
	}
	w = r.do("POST", "/__holocron/url", `{"url":"https://work.example"}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("an address already saved for another server: %d %s", w.Code, w.Body)
	}
	r.store.saveErr = errors.New("disk full")
	if w = r.do("POST", "/__holocron/url", `{"url":"https://ok.example"}`); w.Code != http.StatusInternalServerError {
		t.Errorf("save failure should be a 500, got %d", w.Code)
	}
	local := newRig(settings.Settings{})
	if w := local.do("POST", "/__holocron/url", `{"url":"https://ok.example"}`); w.Code != http.StatusConflict || len(local.store.st.Servers) != 0 {
		t.Errorf("url while local: %d", w.Code)
	}
}

func TestSwitchEndpointRules(t *testing.T) {
	r := newRig(twoServers())

	// Before the window reached the server's page, a request to switch to another
	// server changes nothing: the window is just brought to the start page.
	w := r.do("GET", "/__holocron/switch?s=b", "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("switch before landing: %d %q", w.Code, w.Header().Get("Location"))
	}
	if r.shell.Scope() != "a" || r.store.saves != 0 {
		t.Error("a switch to another server while the window is not on a server's page must change nothing")
	}

	// Going home is never refused, whatever the shell thinks the window shows.
	w = r.do("GET", "/__holocron/switch?s=local", "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || !r.shell.Info().Local() || r.store.st.ActiveScope != "" {
		t.Errorf("going home before landing: %d %q scope=%s", w.Code, w.Header().Get("Location"), r.shell.Scope())
	}
	if r.changed != 1 {
		t.Errorf("the menu must be told, got %d", r.changed)
	}
	// An empty target also means home.
	r.do("POST", "/__holocron/scope", `{"scope":"a"}`)
	r.do("GET", "/__holocron/switch", "")
	if !r.shell.Info().Local() {
		t.Error("no target means this computer")
	}

	r.do("POST", "/__holocron/scope", `{"scope":"a"}`)
	r.do("POST", "/__holocron/probe", "{}") // the window landed on server a
	before := r.changed
	w = r.do("GET", "/__holocron/switch?s=b", "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || r.shell.Scope() != "b" || r.store.st.ActiveScope != "b" {
		t.Errorf("switch to another server: %d %q scope=%s", w.Code, w.Header().Get("Location"), r.shell.Scope())
	}
	if r.changed != before+1 {
		t.Errorf("the menu must be told, got %d", r.changed)
	}

	r.do("POST", "/__holocron/probe", "{}")
	w = r.do("GET", "/__holocron/switch?s=local&manage=1", "")
	if w.Header().Get("Location") != "/#manage-servers" || !r.shell.Info().Local() {
		t.Errorf("switch to this computer with the server list: %q local=%v", w.Header().Get("Location"), r.shell.Info().Local())
	}

	// An unknown scope is ignored, and the mark that lets the page change to
	// another server is gone once the scope changed: a second beacon does nothing.
	r.do("POST", "/__holocron/scope", `{"scope":"a"}`)
	r.do("POST", "/__holocron/probe", "{}")
	if w = r.do("GET", "/__holocron/switch?s=nope", ""); w.Header().Get("Location") != "/" || r.shell.Scope() != "a" {
		t.Errorf("unknown scope: %q scope=%s", w.Header().Get("Location"), r.shell.Scope())
	}
	r.do("GET", "/__holocron/switch?s=b", "")
	r.do("GET", "/__holocron/switch?s=a", "")
	if r.shell.Scope() != "b" {
		t.Errorf("once the window left the server's page it cannot switch to another server again, scope=%s", r.shell.Scope())
	}
}

func TestOpenEndpointOnlyForRemotePageAndWebURLs(t *testing.T) {
	r := newRig(twoServers())
	open := func(u string) int { return r.do("GET", "/__holocron/open?u="+u, "").Code }

	if open("https%3A%2F%2Fgithub.com%2Fgerp93") != http.StatusForbidden {
		t.Error("open must be refused while the window is not on a server's page")
	}
	r.probe = nil
	r.do("POST", "/__holocron/probe", "{}")
	if got := open("https%3A%2F%2Fgithub.com%2Fgerp93"); got != http.StatusNoContent {
		t.Fatalf("open = %d", got)
	}
	if len(r.opened) != 1 || r.opened[0] != "https://github.com/gerp93" {
		t.Errorf("opened %v", r.opened)
	}
	for _, bad := range []string{"file%3A%2F%2F%2Fc%3A%2Fwindows%2Fsystem32%2Fcalc.exe", "javascript%3Aalert(1)", "calc.exe", ""} {
		if open(bad) != http.StatusForbidden {
			t.Errorf("open(%q) should be refused", bad)
		}
	}
	if len(r.opened) != 1 {
		t.Errorf("refused links were opened anyway: %v", r.opened)
	}
}

func TestCheckRemote(t *testing.T) {
	r := newRig(twoServers())
	ctx := context.Background()
	r.probe = errors.New("down")
	if r.shell.CheckRemote(ctx) {
		t.Error("nothing to fall back from before the window reached the server")
	}
	r.probe = nil
	r.do("POST", "/__holocron/probe", "{}")
	if r.shell.CheckRemote(ctx) {
		t.Error("a reachable server needs no fallback")
	}
	r.probe = errors.New("down")
	if !r.shell.CheckRemote(ctx) {
		t.Error("an unreachable server after landing there must fall back to the retry page")
	}
	if r.shell.RemoteActive() {
		t.Error("fallback should clear the remote mark")
	}
}

func TestShellGuardScriptUsesTheActiveServer(t *testing.T) {
	r := newRig(twoServers())
	js := r.shell.GuardScript()
	if !strings.Contains(js, `"https://home.example:8101"`) || !strings.Contains(js, `{"id":"b","name":"Work","active":false}`) {
		t.Errorf("script: %s", js)
	}
	r.shell.Select("b")
	if js = r.shell.GuardScript(); !strings.Contains(js, `"https://work.example"`) {
		t.Error("the script follows the active server")
	}
}

// The page the window shows, end to end over real HTTP: a server that is up,
// one that answers 502 (tailscale serve with the web server behind it down), and
// a port nothing listens on.
func TestConnectingFlowOverRealHTTP(t *testing.T) {
	status := 200
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer up.Close()

	st := &fakeStore{st: settings.Settings{
		Servers:     []settings.Server{{ID: "x", Name: "Test", URL: up.URL}},
		ActiveScope: "x",
	}}
	shell := New(Config{Load: st.load, Save: st.save}) // the real Probe
	h := shell.Middleware(http.NotFoundHandler())
	probe := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/__holocron/probe", nil))
		return w.Body.String()
	}

	if body := probe(); !strings.Contains(body, `"ok":true`) {
		t.Errorf("up: %s", body)
	}
	status = 502
	if body := probe(); !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "502") {
		t.Errorf("502: %s", body)
	}
	up.Close()
	if body := probe(); !strings.Contains(body, `"ok":false`) {
		t.Errorf("closed: %s", body)
	}
}
