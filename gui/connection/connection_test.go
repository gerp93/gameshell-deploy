package connection

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestConnectingPage(t *testing.T) {
	page := ConnectingPage(`https://h.example:8101/"><script>x</script>`, DefaultHolocronURL)
	if strings.Contains(page, "{{") {
		t.Error("unreplaced placeholder in the page")
	}
	if strings.Contains(page, `"><script>x</script>`) {
		t.Error("address was not escaped")
	}
	for _, want := range []string{"Can't reach the Holocron", "every 15 seconds", "Use this computer instead", `post("probe")`, "var SECS=15;"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestGuardScript(t *testing.T) {
	js := GuardScript("https://holocron.example.ts.net:8101", "http://wails.localhost")
	if strings.Contains(js, "{{") {
		t.Error("unreplaced placeholder in the script")
	}
	for _, want := range []string{`"https://holocron.example.ts.net:8101"`, `"http://wails.localhost"`, "/__holocron/open?u="} {
		if !strings.Contains(js, want) {
			t.Errorf("script lacks %q", want)
		}
	}
}
