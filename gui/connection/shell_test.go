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
	shell  *Shell
	store  *fakeStore
	probe  error
	opened []string
	h      http.Handler
}

func newRig(st settings.Settings) *rig {
	r := &rig{store: &fakeStore{st: st}}
	r.shell = New(Config{
		AppBase:      "http://wails.localhost",
		OpenExternal: func(u string) { r.opened = append(r.opened, u) },
		Probe:        func(context.Context, string) error { return r.probe },
		Load:         r.store.load,
		Save:         r.store.save,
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

func TestDefaultsToThisComputer(t *testing.T) {
	r := newRig(settings.Settings{})
	if info := r.shell.Info(); info.Mode != ModeLocal || info.HolocronURL != DefaultHolocronURL {
		t.Errorf("fresh settings gave %+v", info)
	}
	if body := r.do("GET", "/", "").Body.String(); body != "bundled:/" {
		t.Errorf("local mode must serve the bundled UI, got %q", body)
	}
}

func TestNeverTouchesTheNetworkOrSettingsUnlessAsked(t *testing.T) {
	r := newRig(settings.Settings{Theme: "neon"})
	probed := false
	r.shell = New(Config{
		Probe: func(context.Context, string) error { probed = true; return nil },
		Load:  r.store.load,
		Save:  r.store.save,
	})
	h := r.shell.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if probed {
		t.Error("a fresh install in local mode must not probe any Holocron address")
	}
	if _, err := r.shell.Set(ModeLocal, ""); err != nil {
		t.Fatal(err)
	}
	if r.store.st.HolocronURL != "" {
		t.Errorf("choosing this computer wrote a Holocron address into the settings: %q", r.store.st.HolocronURL)
	}
	// Going to the Holocron without typing an address uses the suggested one, but
	// still does not store it; only an address the user entered is stored.
	if info, _ := r.shell.Set(ModeHolocron, ""); info.HolocronURL != DefaultHolocronURL || r.store.st.HolocronURL != "" {
		t.Errorf("unexpected: %+v stored %q", info, r.store.st.HolocronURL)
	}
	if _, err := r.shell.Set(ModeHolocron, "https://mine.example:1"); err != nil || r.store.st.HolocronURL != "https://mine.example:1" {
		t.Errorf("entered address not stored: %v %q", err, r.store.st.HolocronURL)
	}
}

func TestRemembersChoice(t *testing.T) {
	r := newRig(settings.Settings{Theme: "neon", LastAppName: "g", Connection: "holocron", HolocronURL: "https://h.example:9/"})
	if info := r.shell.Info(); info.Mode != ModeHolocron || info.HolocronURL != "https://h.example:9" {
		t.Errorf("did not load the stored choice: %+v", info)
	}
	// A new shell over the same store (= the next launch) sees what Set saved.
	if _, err := r.shell.Set(ModeLocal, ""); err != nil {
		t.Fatal(err)
	}
	next := New(Config{Load: r.store.load, Save: r.store.save})
	if next.Mode() != ModeLocal {
		t.Error("the switch back to this computer was not remembered")
	}
	// Other settings in the file survive.
	if r.store.st.Theme != "neon" || r.store.st.LastAppName != "g" {
		t.Errorf("Set clobbered other settings: %+v", r.store.st)
	}
}

func TestBadStoredValuesFallBack(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron", HolocronURL: "ftp://nope"})
	if info := r.shell.Info(); info.Mode != ModeHolocron || info.HolocronURL != DefaultHolocronURL {
		t.Errorf("bad stored address should fall back to the default: %+v", info)
	}
	broken := New(Config{Load: func() (settings.Settings, error) { return settings.Settings{}, errors.New("corrupt") }})
	if broken.Mode() != ModeLocal {
		t.Error("an unreadable settings file must start in local mode")
	}
}

func TestSetValidates(t *testing.T) {
	r := newRig(settings.Settings{})
	if _, err := r.shell.Set(ModeHolocron, "ftp://x"); err == nil {
		t.Error("expected an error for a bad address")
	}
	if r.shell.Mode() != ModeLocal || r.store.saves != 0 {
		t.Error("a rejected address must change nothing")
	}
	info, err := r.shell.Set(ModeHolocron, "")
	if err != nil || info.Mode != ModeHolocron || info.HolocronURL != DefaultHolocronURL {
		t.Errorf("Set(holocron, \"\") = %+v, %v", info, err)
	}
	r.store.saveErr = errors.New("disk full")
	if _, err := r.shell.Set(ModeLocal, ""); err == nil || r.shell.Mode() != ModeHolocron {
		t.Error("a failed save must not change the mode in memory")
	}
}

func TestHolocronModeServesConnectingPage(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron"})
	for _, p := range []string{"/", "/index.html"} {
		w := r.do("GET", p, "")
		if !strings.Contains(w.Body.String(), "Connecting to the Holocron") {
			t.Errorf("%s: want the connecting page, got %q", p, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: start page must not be cached", p)
		}
	}
	if body := r.do("GET", "/assets/app.js", "").Body.String(); body != "bundled:/assets/app.js" {
		t.Errorf("other paths still come from the bundle, got %q", body)
	}
}

func TestProbeEndpoint(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron"})

	r.probe = errors.New("It did not answer in time.")
	w := r.do("POST", "/__holocron/probe", "{}")
	if !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "did not answer in time") {
		t.Errorf("unreachable: %s", w.Body)
	}
	if r.shell.RemoteActive() {
		t.Error("an unreachable Holocron must not mark the window as on the remote page")
	}

	r.probe = nil
	w = r.do("POST", "/__holocron/probe", "{}")
	if !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), DefaultHolocronURL) {
		t.Errorf("reachable: %s", w.Body)
	}
	if !r.shell.RemoteActive() {
		t.Error("a successful probe should mark the window as heading for the remote page")
	}

	if got := r.do("GET", "/__holocron/probe", "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("GET probe = %d", got)
	}
	// Serving the start page again (reconnect, switch) clears the remote mark.
	r.do("GET", "/", "")
	if r.shell.RemoteActive() {
		t.Error("the start page should clear the remote mark")
	}
}

func TestLocalEndpointSwitchesBack(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron"})
	if w := r.do("POST", "/__holocron/local", "{}"); w.Code != 200 {
		t.Fatalf("local: %d %s", w.Code, w.Body)
	}
	if r.shell.Mode() != ModeLocal || r.store.st.Connection != ModeLocal {
		t.Error("the connecting page's button must switch back to this computer and remember it")
	}
	if body := r.do("GET", "/", "").Body.String(); body != "bundled:/" {
		t.Errorf("after switching back / is the bundled UI, got %q", body)
	}
}

func TestURLEndpoint(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron"})
	w := r.do("POST", "/__holocron/url", `{"url":"https://other.example:1234/"}`)
	if w.Code != 200 || r.shell.Info().HolocronURL != "https://other.example:1234" {
		t.Errorf("url: %d %s %+v", w.Code, w.Body, r.shell.Info())
	}
	w = r.do("POST", "/__holocron/url", `{"url":"gopher://x"}`)
	if w.Code != http.StatusBadRequest || r.shell.Info().HolocronURL != "https://other.example:1234" {
		t.Errorf("bad address: %d %s", w.Code, w.Body)
	}
	r.store.saveErr = errors.New("disk full")
	if w = r.do("POST", "/__holocron/url", `{"url":"https://ok.example"}`); w.Code != http.StatusInternalServerError {
		t.Errorf("save failure should be a 500, got %d", w.Code)
	}
}

func TestOpenEndpointOnlyForRemotePageAndWebURLs(t *testing.T) {
	r := newRig(settings.Settings{Connection: "holocron"})
	open := func(u string) int { return r.do("GET", "/__holocron/open?u="+u, "").Code }

	if open("https%3A%2F%2Fgithub.com%2Fgerp93") != http.StatusForbidden {
		t.Error("open must be refused while the window is not on the Holocron page")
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
	r := newRig(settings.Settings{Connection: "holocron"})
	ctx := context.Background()
	r.probe = errors.New("down")
	if r.shell.CheckRemote(ctx) {
		t.Error("nothing to fall back from before the window reached the Holocron")
	}
	r.probe = nil
	r.do("POST", "/__holocron/probe", "{}")
	if r.shell.CheckRemote(ctx) {
		t.Error("a reachable Holocron needs no fallback")
	}
	r.probe = errors.New("down")
	if !r.shell.CheckRemote(ctx) {
		t.Error("an unreachable Holocron after landing there must fall back to the retry page")
	}
	if r.shell.RemoteActive() {
		t.Error("fallback should clear the remote mark")
	}
}

// The page the window shows, end to end over real HTTP: a Holocron that is up,
// one that answers 502 (tailscale serve with the web server behind it down), and
// a port nothing listens on.
func TestConnectingFlowOverRealHTTP(t *testing.T) {
	status := 200
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer up.Close()

	st := &fakeStore{st: settings.Settings{Connection: "holocron", HolocronURL: up.URL}}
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
