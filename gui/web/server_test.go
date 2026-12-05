package web

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// fakeAPI has the shapes of method the real backend has: arguments in, a
// value, an error, both, or nothing.
type fakeAPI struct{ last string }

func (f *fakeAPI) Echo(s string) string                 { return s }
func (f *fakeAPI) Fail() error                          { return errors.New("nope") }
func (f *fakeAPI) Pair(a string, n int) (string, error) { return a + strings.Repeat("!", n), nil }
func (f *fakeAPI) PairFail() (string, error)            { return "", errors.New("bad pair") }
func (f *fakeAPI) Nothing()                             { f.last = "nothing" }
func (f *fakeAPI) Struct(req struct {
	Name string `json:"name"`
}) string {
	return "hi " + req.Name
}

var testAssets = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html><html><head><title>x</title></head><body></body></html>")},
	"assets/app.js":        {Data: []byte("console.log(1)")},
	"assets/app.css":       {Data: []byte("body{}")},
	"manifest.webmanifest": {Data: []byte(`{"name":"x"}`)},
}

func newTestServer(t *testing.T) (*Server, *Hub) {
	t.Helper()
	hub := NewHub()
	srv, err := New(Config{
		API:           &fakeAPI{},
		Hub:           hub,
		Assets:        testAssets,
		AllowedLogins: []string{"Kaleb@Example.com", " other@example.com "},
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv, hub
}

func do(srv http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "holocron.example.ts.net"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func withLogin(extra map[string]string) map[string]string {
	h := map[string]string{LoginHeader: "kaleb@example.com"}
	for k, v := range extra {
		h[k] = v
	}
	return h
}

func TestNewRequiresLoginsAndAssets(t *testing.T) {
	hub := NewHub()
	if _, err := New(Config{API: &fakeAPI{}, Hub: hub, Assets: testAssets}); err == nil {
		t.Error("New with no allowed logins should fail")
	}
	if _, err := New(Config{API: &fakeAPI{}, Hub: hub, Assets: testAssets, AllowedLogins: []string{" ", ""}}); err == nil {
		t.Error("New with only blank logins should fail")
	}
	if _, err := New(Config{API: &fakeAPI{}, Hub: hub, Assets: fstest.MapFS{}, AllowedLogins: []string{"a@b"}}); err == nil {
		t.Error("New without a built frontend should fail")
	}
}

func TestLoginAllowlist(t *testing.T) {
	srv, _ := newTestServer(t)
	cases := []struct {
		name    string
		hdr     map[string]string
		allowed bool
	}{
		{"no header", nil, false},
		{"empty header", map[string]string{LoginHeader: ""}, false},
		{"wrong login", map[string]string{LoginHeader: "mallory@example.com"}, false},
		{"prefix of an allowed login", map[string]string{LoginHeader: "kaleb@example.co"}, false},
		{"allowed, other case", map[string]string{LoginHeader: "KALEB@example.com"}, true},
		{"allowed, second entry", map[string]string{LoginHeader: "other@example.com"}, true},
	}
	for _, tc := range cases {
		for _, path := range []string{"/", "/assets/app.js", "/api/Echo"} {
			rec := do(srv, "GET", path, "", tc.hdr)
			denied := rec.Code == http.StatusForbidden
			if denied == tc.allowed {
				t.Errorf("%s GET %s: status %d (allowed=%v)", tc.name, path, rec.Code, tc.allowed)
			}
		}
	}
}

func TestDeniedCallDoesNotRun(t *testing.T) {
	api := &fakeAPI{}
	srv, err := New(Config{API: api, Hub: NewHub(), Assets: testAssets, AllowedLogins: []string{"a@b.c"}})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(srv, "POST", "/api/Nothing", "[]", map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusForbidden || api.last != "" {
		t.Errorf("unauthenticated call: status %d, ran=%q", rec.Code, api.last)
	}
	rec = do(srv, "POST", "/api/Nothing", "[]", map[string]string{"Content-Type": "application/json", LoginHeader: "a@b.c"})
	if rec.Code != http.StatusOK || api.last != "nothing" {
		t.Errorf("authenticated call: status %d, ran=%q", rec.Code, api.last)
	}
}

func TestHealthzNeedsNoLogin(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(srv, "GET", "/healthz", "", nil)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Errorf("healthz: %d %q", rec.Code, rec.Body.String())
	}
}

func TestIndexIsMarkedAsWeb(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(srv, "GET", "/", "", withLogin(nil))
	if !strings.Contains(rec.Body.String(), `<meta name="gsd-web" content="1" />`) {
		t.Errorf("index.html lacks the web marker: %s", rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("index.html should not be cached")
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP = %q", csp)
	}
	if !strings.Contains(do(srv, "GET", "/assets/app.js", "", withLogin(nil)).Header().Get("Cache-Control"), "immutable") {
		t.Errorf("hashed assets should be cached")
	}
}

// By default the UI cannot be framed by anything; the desktop app's origins can
// be allowed, and nothing else about access changes.
func TestFramingIsForbiddenUnlessAllowed(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(srv, "GET", "/", "", withLogin(nil))
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("default must forbid framing: XFO=%q CSP=%q", rec.Header().Get("X-Frame-Options"), rec.Header().Get("Content-Security-Policy"))
	}
}

func TestFramingCanBeAllowedForTheDesktopApp(t *testing.T) {
	hub := NewHub()
	srv, err := New(Config{
		API: &fakeAPI{}, Hub: hub, Assets: testAssets,
		AllowedLogins:  []string{"kaleb@example.com"},
		FrameAncestors: []string{"http://wails.localhost", " wails://wails "},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/assets/app.js", "/healthz"} {
		rec := do(srv, "GET", path, "", withLogin(nil))
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors http://wails.localhost wails://wails;") {
			t.Errorf("%s: CSP = %q", path, csp)
		}
		if strings.Contains(csp, "'none'") && strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s: still forbids framing: %q", path, csp)
		}
		if rec.Header().Get("X-Frame-Options") != "" {
			t.Errorf("%s: X-Frame-Options cannot name an origin and would block the frame: %q", path, rec.Header().Get("X-Frame-Options"))
		}
		// Everything else in the policy is unchanged.
		for _, want := range []string{"default-src 'self'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP lost %q: %q", path, want, csp)
			}
		}
		if rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: other headers changed", path)
		}
	}
	// The access check is the same as ever: no login, no UI, framed or not.
	if rec := do(srv, "GET", "/", "", nil); rec.Code != http.StatusForbidden {
		t.Errorf("without a login: %d", rec.Code)
	}
}

func TestFrameAncestorsMustBePlainOrigins(t *testing.T) {
	for _, bad := range []string{"*", "https://*.example.com", "http://a.example/path", "'self'", "http://a.example; script-src *", "wails.localhost", "https://a.example https://b.example"} {
		_, err := New(Config{
			API: &fakeAPI{}, Hub: NewHub(), Assets: testAssets,
			AllowedLogins: []string{"a@example.com"}, FrameAncestors: []string{bad},
		})
		if err == nil {
			t.Errorf("frame ancestor %q should be refused", bad)
		}
	}
}

func call(srv http.Handler, method, body string, extra map[string]string) *httptest.ResponseRecorder {
	h := withLogin(map[string]string{"Content-Type": "application/json"})
	for k, v := range extra {
		h[k] = v
	}
	return do(srv, "POST", "/api/"+method, body, h)
}

func TestCallShapes(t *testing.T) {
	srv, _ := newTestServer(t)
	cases := []struct {
		method, body string
		status       int
		want         string
	}{
		{"Echo", `["hello"]`, 200, `"hello"`},
		{"Pair", `["a", 3]`, 200, `"a!!!"`},
		{"Nothing", `[]`, 200, `null`},
		{"Struct", `[{"name":"Kaleb","extra":"ignored"}]`, 200, `"hi Kaleb"`},
		{"Fail", `[]`, 500, `"error":"nope"`},
		{"PairFail", `[]`, 500, `"error":"bad pair"`},
		{"Echo", `[]`, 400, `takes 1 argument`},
		{"Echo", `["a","b"]`, 400, `takes 1 argument`},
		{"Echo", `[5]`, 400, `argument 1`},
		{"Echo", `{"not":"an array"}`, 400, `JSON array`},
		{"Missing", `[]`, 404, `unknown method`},
	}
	for _, tc := range cases {
		rec := call(srv, tc.method, tc.body, nil)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s %s: %d %q, want %d containing %q", tc.method, tc.body, rec.Code, strings.TrimSpace(rec.Body.String()), tc.status, tc.want)
		}
	}
}

func TestCallRefusesCrossSiteRequests(t *testing.T) {
	srv, _ := newTestServer(t)
	good := `["x"]`

	// Same origin: what the page itself sends.
	rec := call(srv, "Echo", good, map[string]string{"Origin": "https://holocron.example.ts.net", "Sec-Fetch-Site": "same-origin"})
	if rec.Code != 200 {
		t.Errorf("same-origin call refused: %d %s", rec.Code, rec.Body.String())
	}
	// No Origin at all (curl, scripts): not a browser, so not CSRF.
	if rec := call(srv, "Echo", good, nil); rec.Code != 200 {
		t.Errorf("origin-less call refused: %d", rec.Code)
	}

	refused := []struct {
		name string
		hdr  map[string]string
	}{
		{"other origin", map[string]string{"Origin": "https://evil.example"}},
		{"other port, same host", map[string]string{"Origin": "https://holocron.example.ts.net:8443"}},
		{"null origin", map[string]string{"Origin": "null"}},
		{"cross-site fetch metadata", map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"same-site fetch metadata", map[string]string{"Sec-Fetch-Site": "same-site"}},
	}
	for _, tc := range refused {
		if rec := call(srv, "Echo", good, tc.hdr); rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", tc.name, rec.Code)
		}
	}

	// A plain HTML form cannot send JSON.
	for _, ct := range []string{"application/x-www-form-urlencoded", "text/plain", "multipart/form-data"} {
		rec = do(srv, "POST", "/api/Echo", `["x"]`, withLogin(map[string]string{"Content-Type": ct}))
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s post: status %d", ct, rec.Code)
		}
	}
	// Preflights and other verbs are not served, and no CORS headers ever appear.
	for _, method := range []string{"OPTIONS", "GET", "PUT", "DELETE"} {
		rec := do(srv, method, "/api/Echo", "", withLogin(map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"}))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/Echo: status %d, want 405", method, rec.Code)
		}
		for h := range rec.Header() {
			if strings.HasPrefix(strings.ToLower(h), "access-control-") {
				t.Errorf("%s response carries CORS header %s", method, h)
			}
		}
	}
	// Static pages are read-only too.
	if rec := do(srv, "POST", "/", "", withLogin(nil)); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /: %d", rec.Code)
	}
	// The event stream is same-origin only as well.
	if rec := do(srv, "GET", "/api/events", "", withLogin(map[string]string{"Origin": "https://evil.example"})); rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin events: %d", rec.Code)
	}
}

func TestCallBodyLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	big := `["` + strings.Repeat("a", maxBody+10) + `"]`
	if rec := call(srv, "Echo", big, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", rec.Code)
	}
}

func newLogger(w io.Writer) *log.Logger { return log.New(w, "", 0) }

func TestRequestLogNeverHoldsBodiesOrQueries(t *testing.T) {
	var sb strings.Builder
	srv, err := New(Config{
		API: &fakeAPI{}, Hub: NewHub(), AllowedLogins: []string{"kaleb@example.com"},
		Assets: testAssets,
		Logger: newLogger(&sb),
	})
	if err != nil {
		t.Fatal(err)
	}
	call(srv, "Echo", `["TOP-SECRET-VALUE"]`, nil)
	do(srv, "GET", "/?token=ALSO-SECRET", "", withLogin(nil))
	if got := sb.String(); strings.Contains(got, "SECRET") || !strings.Contains(got, "/api/Echo") {
		t.Errorf("request log = %q", got)
	}
}

func TestEventsStreamAndReplay(t *testing.T) {
	srv, hub := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	hub.Publish("create:log", map[string]string{"text": "before any browser"})

	open := func(lastID string) (*http.Response, *bufio.Scanner) {
		req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
		req.Header.Set(LoginHeader, "kaleb@example.com")
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, bufio.NewScanner(resp.Body)
	}
	readEvent := func(sc *bufio.Scanner) (id, name, data string) {
		timer := time.AfterFunc(5*time.Second, func() { t.Error("timed out waiting for an event") })
		defer timer.Stop()
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id: "):
				id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && name != "":
				return
			}
		}
		t.Fatal("stream ended")
		return
	}

	// A fresh page load gets the runs snapshot (unnumbered), then only what
	// happens from now on.
	resp, sc := open("")
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	id, name, data := readEvent(sc)
	if name != SnapshotEvent || id != "" {
		t.Errorf("fresh stream should start with the snapshot, got id=%s name=%s data=%s", id, name, data)
	}
	hub.Publish("create:log", map[string]string{"text": "live"})
	id, name, data = readEvent(sc)
	if name != "create:log" || id != "2" || !strings.Contains(data, "live") {
		t.Errorf("fresh stream got id=%s name=%s data=%s", id, name, data)
	}
	resp.Body.Close()

	// A reconnecting one is replayed what it missed.
	hub.Publish("create:exit", map[string]any{"appName": "g", "code": 0})
	resp, sc = open("1")
	defer resp.Body.Close()
	id, name, _ = readEvent(sc)
	if id != "2" || name != "create:log" {
		t.Errorf("replay first = %s %s", id, name)
	}
	id, name, data = readEvent(sc)
	var exit struct {
		AppName string `json:"appName"`
	}
	_ = json.Unmarshal([]byte(data), &exit)
	if id != "3" || name != "create:exit" || exit.AppName != "g" {
		t.Errorf("replay second = %s %s %s", id, name, data)
	}

	// A last id the hub cannot resume from (the server restarted) is treated
	// as a fresh page load.
	resp3, sc3 := open("999")
	defer resp3.Body.Close()
	if _, name, _ := readEvent(sc3); name != SnapshotEvent {
		t.Errorf("unresumable id should get the snapshot, got %s", name)
	}

	// Events need a login, like everything else.
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Errorf("events without login: %d", resp2.StatusCode)
	}
}

func TestHubDropsSlowSubscribers(t *testing.T) {
	hub := NewHub()
	_, ch, cancel := hub.Subscribe(0, true)
	defer cancel()
	for i := 0; i < subscriberBuffer+5; i++ {
		hub.Publish("x", i)
	}
	n := 0
	for range ch { // closed once it fell behind
		n++
	}
	if n != subscriberBuffer {
		t.Errorf("drained %d events, want %d", n, subscriberBuffer)
	}
	// History still lets it catch up on reconnect.
	replay, _, cancel2 := hub.Subscribe(uint64(n), false)
	defer cancel2()
	if len(replay) != 5 {
		t.Errorf("replayed %d events, want 5", len(replay))
	}
}

func TestManifestIsServedWithItsType(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(srv, "GET", "/manifest.webmanifest", "", withLogin(nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/manifest+json") {
		t.Errorf("manifest: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestHubRunSnapshot(t *testing.T) {
	hub := NewHub()
	hub.Publish("run:start", map[string]any{"kind": "create", "appName": "g", "params": [][2]string{{"Region", "nyc3"}}})
	hub.Publish("create:log", map[string]string{"appName": "g", "stream": "stdout", "text": "Creating Droplet..."})
	hub.Publish("delete:exit", map[string]any{"appName": "h", "code": 1, "err": "boom"})
	hub.Publish("manage-servers", map[string]string{"appName": "ignored"})

	replay, _, cancel := hub.Subscribe(0, true)
	cancel()
	if len(replay) != 1 || replay[0].Name != SnapshotEvent || replay[0].ID != 0 {
		t.Fatalf("fresh subscribe = %+v", replay)
	}
	var runs []RunState
	if err := json.Unmarshal(replay[0].Data, &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	g, h := runs[0], runs[1]
	if g.Kind != "create" || g.AppName != "g" || !g.Running || len(g.Lines) != 1 || g.Exit != nil || !strings.Contains(string(g.Params), "nyc3") {
		t.Errorf("create run = %+v", g)
	}
	if h.Kind != "delete" || h.Running || h.Exit == nil || h.Exit.Code != 1 || h.Exit.Err != "boom" {
		t.Errorf("delete run = %+v", h)
	}

	// A new start of the same kind replaces the old run's log and result.
	hub.Publish("create:exit", map[string]any{"appName": "g", "code": 0})
	hub.Publish("run:start", map[string]any{"kind": "create", "appName": "g"})
	replay, _, cancel = hub.Subscribe(0, true)
	cancel()
	_ = json.Unmarshal(replay[0].Data, &runs)
	if !runs[0].Running || len(runs[0].Lines) != 0 || runs[0].Exit != nil {
		t.Errorf("restarted run = %+v", runs[0])
	}

	// A successful teardown drops the deploy's history; a new deploy drops the
	// teardown's.
	hub.Publish("create:exit", map[string]any{"appName": "g", "code": 0})
	hub.Publish("run:start", map[string]any{"kind": "delete", "appName": "g"})
	hub.Publish("delete:exit", map[string]any{"appName": "g", "code": 0})
	replay, _, cancel = hub.Subscribe(0, true)
	cancel()
	_ = json.Unmarshal(replay[0].Data, &runs)
	for _, r := range runs {
		if r.AppName == "g" && r.Kind == "create" {
			t.Errorf("create history should be gone after a teardown: %+v", runs)
		}
	}
	hub.Publish("run:start", map[string]any{"kind": "create", "appName": "g"})
	replay, _, cancel = hub.Subscribe(0, true)
	cancel()
	_ = json.Unmarshal(replay[0].Data, &runs)
	for _, r := range runs {
		if r.AppName == "g" && r.Kind == "delete" {
			t.Errorf("delete history should be gone after a new deploy: %+v", runs)
		}
	}
}
