package connection

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"gameshell-deploy-gui/settings"
)

// Runs the injected guard script in a real (headless) Chrome against stand-in
// server pages that behave like the deploy server's web UI:
//
//   - the same strict Content-Security-Policy as web/server.go,
//   - a client-side router (history.pushState) and a page that wipes <body>,
//
// and checks the switcher is (re)added, and that the one-click way home
// (Ctrl+Shift+L) really navigates to the shell's switch endpoint. The script is
// loaded as a same-origin <script src> here because the page's CSP allows
// that; in the app it is evaluated by the webview, which a page's CSP does not
// restrict. Skipped when no Chrome/Chromium is found (set CHROME_BIN to point at
// one).

// The deploy server's Content-Security-Policy (web/server.go).
const standInCSP = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

func findChrome() string {
	if p := os.Getenv("CHROME_BIN"); p != "" {
		return p
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	for _, p := range []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

type standIn struct {
	*httptest.Server
	shell *Shell
	home  *httptest.Server // the app's own origin: the shell's endpoints
	mu    sync.Mutex
	seen  []string // paths the app's origin was asked for
}

func (s *standIn) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// newStandIn starts the stand-in deploy server and the app's own origin (the
// shell's middleware, with a bundled page that says "BUNDLED").
func newStandIn(t *testing.T, appScript string) *standIn { return newStandInTLS(t, appScript, false) }

// newStandInTLS is newStandIn with the deploy server on https (as a real one is,
// behind tailscale serve) while the app's own origin stays http (Wails on Windows).
func newStandInTLS(t *testing.T, appScript string, useTLS bool) *standIn {
	t.Helper()
	s := &standIn{}
	s.home = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, r.URL.RequestURI())
		s.mu.Unlock()
		s.shell.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!doctype html><title>bundled</title><body>BUNDLED-UI</body>"))
		})).ServeHTTP(w, r)
	}))
	t.Cleanup(s.home.Close)

	var inject string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", standInCSP)
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		switch r.URL.Path {
		case "/inject.js":
			h.Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte(inject))
		case "/app.js":
			h.Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte(appScript))
		default:
			h.Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>stand-in</title></head>` +
				`<body><div id="app">route</div><script src="/inject.js"></script><script src="/app.js"></script></body></html>`))
		}
	})
	if useTLS {
		s.Server = httptest.NewTLSServer(handler)
	} else {
		s.Server = httptest.NewServer(handler)
	}
	t.Cleanup(s.Server.Close)

	st := &fakeStore{st: settings.Settings{
		Servers:     []settings.Server{{ID: "x", Name: "Stand-in", URL: s.Server.URL}},
		ActiveScope: "x",
	}}
	s.shell = New(Config{AppBase: s.home.URL, Load: st.load, Save: st.save,
		Probe: func(context.Context, string) error { return nil }})
	// The window reached the server's page, as the connecting page's probe records.
	// (The shell's own probe is faked here: the stand-in's certificate is self-signed.)
	req, _ := http.NewRequest("POST", s.home.URL+"/__holocron/probe", strings.NewReader("{}"))
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
	}
	inject = s.shell.GuardScript()
	return s
}

// dump loads url in headless Chrome, lets virtual time pass, and returns the DOM.
func dump(t *testing.T, chrome, url string) string {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chrome,
		"--headless=new", "--disable-gpu", "--no-sandbox", "--no-first-run", "--ignore-certificate-errors",
		"--user-data-dir="+dir, "--virtual-time-budget=12000", "--dump-dom", url)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("chrome: %v: %s", err, stderr.String())
	}
	if testing.Verbose() {
		t.Logf("chrome stderr: %s", stderr.String())
	}
	return string(out)
}

func needChrome(t *testing.T) string {
	t.Helper()
	chrome := findChrome()
	if chrome == "" {
		t.Skip("no Chrome/Chromium found (set CHROME_BIN)")
	}
	return chrome
}

// The switcher is added, and comes back after a client-side route change and
// after the page replaces its whole <body>: the cases a one-shot injection misses.
func TestGuardScriptSurvivesRoutesAndBodyReplacement(t *testing.T) {
	chrome := needChrome(t)
	s := newStandIn(t, `
setTimeout(function(){history.pushState({}, '', '/two'); document.getElementById('app').textContent = 'route two'}, 300);
setTimeout(function(){document.body.innerHTML = '<div id="app">wiped</div>'}, 1000);
setTimeout(function(){document.body.setAttribute('data-done', location.pathname)}, 6000);
`)
	dom := dump(t, chrome, s.URL+"/")
	if !strings.Contains(dom, `data-gsd-switch`) {
		t.Errorf("the switcher is not in the page after the body was replaced:\n%s", dom)
	}
	if !strings.Contains(dom, `data-done="/two"`) || !strings.Contains(dom, "wiped") {
		t.Errorf("the stand-in page did not run as intended:\n%s", dom)
	}
	if got := s.paths(); len(got) > 1 { // only the probe: nothing navigated away
		t.Errorf("the window must stay on the server's page, app origin was asked for %v", got)
	}
}

// The script is run again and again (the shell re-injects it every few seconds):
// a second and third run leave exactly one switcher and throw nothing.
func TestGuardScriptIsIdempotent(t *testing.T) {
	chrome := needChrome(t)
	s := newStandIn(t, `
for (var i = 0; i < 2; i++) {
  var el = document.createElement('script'); el.src = '/inject.js?again=' + i; document.body.appendChild(el);
}
window.addEventListener('error', function(e){ document.documentElement.setAttribute('data-error', String(e.message)) });
setTimeout(function(){
  document.body.setAttribute('data-switchers', String(document.querySelectorAll('[data-gsd-switch]').length));
}, 5000);
`)
	dom := dump(t, chrome, s.URL+"/")
	if !strings.Contains(dom, `data-switchers="1"`) {
		t.Errorf("want exactly one switcher: %s", dom)
	}
	if strings.Contains(dom, "data-error") {
		t.Errorf("a re-run threw: %s", dom)
	}
}

// Ctrl+Shift+L in the page goes to the shell's switch endpoint, which brings the
// window home: the bundled page is what ends up showing, and the scope is saved.
func TestShortcutInThePageGoesHome(t *testing.T) {
	chrome := needChrome(t)
	s := newStandIn(t, `
setTimeout(function(){
  document.dispatchEvent(new KeyboardEvent('keydown', {key: 'L', ctrlKey: true, shiftKey: true, bubbles: true, cancelable: true}));
}, 1500);
`)
	dom := dump(t, chrome, s.URL+"/")
	if !strings.Contains(dom, "BUNDLED-UI") {
		t.Errorf("the window did not end up on the app's own page:\n%s", dom)
	}
	if !s.shell.Info().Local() {
		t.Errorf("scope = %q, want this computer", s.shell.Scope())
	}
	found := false
	for _, p := range s.paths() {
		if strings.HasPrefix(p, "/__holocron/switch?s=local") {
			found = true
		}
	}
	if !found {
		t.Errorf("the switch endpoint was not asked: %v", s.paths())
	}
}

// A real deploy server is https while the app's own origin is http: the way home
// must work across that boundary too.
func TestShortcutInAnHTTPSPageGoesHome(t *testing.T) {
	chrome := needChrome(t)
	s := newStandInTLS(t, `
setTimeout(function(){
  document.dispatchEvent(new KeyboardEvent('keydown', {key: 'l', ctrlKey: true, shiftKey: true, bubbles: true, cancelable: true}));
}, 1500);
`, true)
	if !strings.HasPrefix(s.URL, "https://") {
		t.Fatalf("stand-in is not https: %s", s.URL)
	}
	// The final DOM of a navigation that crosses from https to http is not a
	// reliable thing to dump (the dump can run while the window is between pages),
	// so what counts is what the app's origin was asked: the switch request, then
	// the start page the redirect leads to.
	dump(t, chrome, s.URL+"/")
	paths := s.paths()
	sw := -1
	for i, p := range paths {
		if strings.HasPrefix(p, "/__holocron/switch?s=local") {
			sw = i
		}
	}
	if sw < 0 || !s.shell.Info().Local() {
		t.Fatalf("an https page could not ask to go home (scope %q): %v", s.shell.Scope(), paths)
	}
	if sw == len(paths)-1 || paths[len(paths)-1] != "/" {
		t.Errorf("the redirect to the start page did not follow the switch request: %v", paths)
	}
}
