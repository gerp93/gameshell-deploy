package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// What a real browser does with the server's framing headers: the desktop app
// shows this web UI in a frame under its own scope bar, so the server must be
// framable by exactly that origin when allowed, and by nothing otherwise.
// Skipped when no Chrome/Chromium is found (set CHROME_BIN to point at one).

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

// framedPageSays loads a page at parentOrigin that frames the web server at child
// and returns what the framed page reported to it (empty when it never loaded).
func framedPageSays(t *testing.T, frameAncestors func(parentOrigin string) []string, tune func(*Server)) string {
	t.Helper()
	chrome := findChrome()
	if chrome == "" {
		t.Skip("no Chrome/Chromium found (set CHROME_BIN)")
	}

	// The "app window": a page on its own origin with a frame and a listener.
	var childURL string
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><body><iframe src="` + childURL + `/" sandbox="allow-scripts allow-same-origin"></iframe>` +
			`<script>window.addEventListener('message',function(e){document.body.setAttribute('data-said',String(e.data))})</script></body>`))
	}))
	defer parent.Close()

	assets := fstest.MapFS{
		"index.html":     {Data: []byte(`<!doctype html><html><body><script src="/assets/said.js"></script></body></html>`)},
		"assets/said.js": {Data: []byte(`parent.postMessage('framed-ok','*')`)},
	}
	srv, err := New(Config{
		API: &fakeAPI{}, Hub: NewHub(), Assets: assets,
		AllowedLogins: []string{"t@x.test"}, FrameAncestors: frameAncestors(parent.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if tune != nil {
		tune(srv)
	}
	// Stands in for `tailscale serve`, which adds the login header.
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(LoginHeader, "t@x.test")
		srv.ServeHTTP(w, r)
	}))
	defer child.Close()
	childURL = child.URL

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, chrome,
		"--headless=new", "--disable-gpu", "--no-sandbox", "--no-first-run", "--user-data-dir="+t.TempDir(),
		"--virtual-time-budget=8000", "--dump-dom", parent.URL+"/").Output()
	if err != nil {
		t.Fatalf("chrome: %v", err)
	}
	dom := string(out)
	if i := strings.Index(dom, `data-said="`); i >= 0 {
		rest := dom[i+len(`data-said="`):]
		return rest[:strings.Index(rest, `"`)]
	}
	return ""
}

func TestBrowserRefusesToFrameTheServerByDefault(t *testing.T) {
	said := framedPageSays(t, func(string) []string { return nil }, nil)
	if said != "" {
		t.Errorf("a default server was framed (page said %q)", said)
	}
}

func TestBrowserFramesTheServerForAllowedOriginOnly(t *testing.T) {
	said := framedPageSays(t, func(parent string) []string { return []string{parent} }, nil)
	if said != "framed-ok" {
		t.Errorf("an allowed origin could not frame the server (page said %q); CORP/CSP/XFO got in the way", said)
	}
	// Another origin is still refused.
	said = framedPageSays(t, func(string) []string { return []string{"http://wails.localhost"} }, nil)
	if said != "" {
		t.Errorf("an origin that is not allowed framed the server (page said %q)", said)
	}
}
