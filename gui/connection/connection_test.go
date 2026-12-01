package connection

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gameshell-deploy-gui/settings"
)

func TestNormalizeMode(t *testing.T) {
	for in, want := range map[string]string{
		"": ModeLocal, "local": ModeLocal, "weird": ModeLocal,
		"holocron": ModeHolocron, " Holocron ": ModeHolocron,
	} {
		if got := NormalizeMode(in); got != want {
			t.Errorf("NormalizeMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	ok := map[string]string{
		"":                                      DefaultHolocronURL,
		"  ":                                    DefaultHolocronURL,
		"https://holocron.example.ts.net:8101/": "https://holocron.example.ts.net:8101",
		"holocron.example.ts.net:8101":          "https://holocron.example.ts.net:8101",
		"http://127.0.0.1:9000":                 "http://127.0.0.1:9000",
		"https://h.example/app/?x=1#frag":       "https://h.example/app",
	}
	for in, want := range ok {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"ftp://h.example", "javascript:alert(1)", "https://", "https://user:pw@h.example", "http://[::1"} {
		_, err := NormalizeURL(in)
		var ae *AddressError
		if !errors.As(err, &ae) {
			t.Errorf("NormalizeURL(%q) error = %v, want an *AddressError", in, err)
		}
	}
}

func TestSameOriginAndOrigin(t *testing.T) {
	base := "https://holocron.example.ts.net:8101"
	for url, want := range map[string]bool{
		base + "/games?x=1":                     true,
		"https://HOLOCRON.example.ts.net:8101/": true,
		"https://holocron.example.ts.net:8200/": false,
		"http://holocron.example.ts.net:8101/":  false,
		"https://github.com/gerp93":             false,
		"data:text/html,x":                      false,
		"/relative":                             false,
	} {
		if got := SameOrigin(url, base); got != want {
			t.Errorf("SameOrigin(%q) = %v, want %v", url, got, want)
		}
	}
	if got := Origin(base + "/a/b"); got != base {
		t.Errorf("Origin = %q", got)
	}
}

func TestIsWebURL(t *testing.T) {
	for in, want := range map[string]bool{
		"https://a.example": true, "http://a.example/x": true,
		"file:///c:/x": false, "javascript:alert(1)": false, "mailto:a@b.c": false, "": false, "/x": false,
	} {
		if got := IsWebURL(in); got != want {
			t.Errorf("IsWebURL(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestProbe(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("probe sent credentials")
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	for _, code := range []int{200, 302, 403, 404} {
		status = code
		if err := Probe(context.Background(), srv.URL); err != nil {
			t.Errorf("HTTP %d should count as reachable, got %v", code, err)
		}
	}
	status = 502
	err := Probe(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("HTTP 502 should be unreachable, got %v", err)
	}
}

func TestProbeClosedPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close() // nothing listens here any more
	err = Probe(context.Background(), "http://"+addr)
	if err == nil {
		t.Fatal("a closed port should be unreachable")
	}
	if strings.HasSuffix(err.Error(), "..") {
		t.Errorf("reason ends in a doubled full stop: %q", err)
	}
	if strings.Contains(err.Error(), "http://") {
		t.Errorf("reason should not repeat the URL: %q", err)
	}
}

func TestProbeTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := Probe(ctx, srv.URL)
	if err == nil || err.Error() != "It did not answer in time." {
		t.Errorf("got %v", err)
	}
}

// escLT is prefix followed by how encoding/json writes "<b>" inside a script:
// a backslash-u escape for "<", never the markup itself.
func escLT(prefix string) string { return prefix + "\\" + "u003cb" + "\\" + "u003e" }

func testInfo() Info {
	return Info{
		Scope: "s1",
		Servers: []settings.Server{
			{ID: "s1", Name: `Home <b>"lab"</b> & co`, URL: "https://home.example.ts.net:8101"},
			{ID: "s2", Name: "Work", URL: "https://work.example"},
		},
	}
}

func TestConnectingPage(t *testing.T) {
	page := ConnectingPage(testInfo())
	if strings.Contains(page, "{{") {
		t.Error("unreplaced placeholder in the page")
	}
	// The user's own text (a server name) is data in a JSON literal: it never
	// appears as markup, and the page puts it on screen with textContent.
	if strings.Contains(page, "<b>") || strings.Contains(page, `"lab"</b>`) {
		t.Error("a server name was not escaped")
	}
	for _, want := range []string{
		escLT(`"name":"Home `), `"url":"https://home.example.ts.net:8101"`, `"secs":15`,
		"Can't reach the deploy server ", "Connecting to the deploy server ", `post("probe")`, `post("scope",`, `post("url",`,
		`"id":"local","name":"This computer"`, `"id":"s2","name":"Work","active":false`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "Holocron") {
		t.Error("the connecting page must not mention Holocron")
	}
}

func TestGuardScript(t *testing.T) {
	js := GuardScript(testInfo(), "http://wails.localhost")
	if strings.Contains(js, "{{") {
		t.Error("unreplaced placeholder in the script")
	}
	for _, want := range []string{
		`"https://home.example.ts.net:8101"`, `"http://wails.localhost"`, "/__holocron/",
		`"open?u="`, "api+\"switch?s=\"", "&manage=1",
		`{"id":"local","name":"This computer","active":false}`, escLT(`{"id":"s1","name":"Home `), `{"id":"s2","name":"Work","active":false}`,
		"location.origin!==remote", "attachShadow", "Manage deploy servers", "Minimize", "data-gsd-switch",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	if strings.Contains(js, "<b>") || strings.Contains(js, "Holocron") {
		t.Error("script must carry names as data only and not mention Holocron")
	}
}

// The injected script is real JavaScript, so a typo in it would only show up in
// the app. Where node is on the PATH (CI has it), have it parse the script and
// the connecting page's script.
func TestInjectedScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	page := ConnectingPage(testInfo())
	start := strings.Index(page, "<script>") + len("<script>")
	end := strings.Index(page, "</script>")
	dir := t.TempDir()
	for name, src := range map[string]string{
		"guard.js": GuardScript(testInfo(), "http://wails.localhost"),
		"page.js":  page[start:end],
	} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", name, err, out)
		}
	}
}
