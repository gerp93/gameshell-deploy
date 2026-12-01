package connection

import (
	"net/http"
	"strings"
	"testing"

	"gameshell-deploy-gui/settings"
)

func TestAllowsFraming(t *testing.T) {
	const win = "http://wails.localhost"
	const mac = "wails://wails"
	tests := []struct {
		name    string
		headers [][2]string
		origin  string
		want    bool
	}{
		{"no headers", nil, win, true},
		{"XFO DENY", [][2]string{{"X-Frame-Options", "DENY"}}, win, false},
		{"XFO deny lower case", [][2]string{{"X-Frame-Options", "deny"}}, win, false},
		{"XFO SAMEORIGIN", [][2]string{{"X-Frame-Options", "SAMEORIGIN"}}, win, false},
		{"XFO ALLOW-FROM is ignored by browsers", [][2]string{{"X-Frame-Options", "ALLOW-FROM http://wails.localhost"}}, win, true},
		{"CSP none", [][2]string{{"Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'"}}, win, false},
		{"CSP self is the server's own origin", [][2]string{{"Content-Security-Policy", "frame-ancestors 'self'"}}, win, false},
		{"CSP lists the windows shell", [][2]string{{"Content-Security-Policy", "frame-ancestors http://wails.localhost wails://wails"}}, win, true},
		{"CSP lists the unix shell", [][2]string{{"Content-Security-Policy", "frame-ancestors http://wails.localhost wails://wails"}}, mac, true},
		{"CSP lists only the other shell", [][2]string{{"Content-Security-Policy", "frame-ancestors wails://wails"}}, win, false},
		{"CSP host without scheme", [][2]string{{"Content-Security-Policy", "frame-ancestors wails.localhost"}}, win, true},
		{"CSP other host", [][2]string{{"Content-Security-Policy", "frame-ancestors https://example.com"}}, win, false},
		{"CSP scheme source", [][2]string{{"Content-Security-Policy", "frame-ancestors http:"}}, win, true},
		{"CSP wildcard covers network schemes only", [][2]string{{"Content-Security-Policy", "frame-ancestors *"}}, win, true},
		{"CSP wildcard does not cover the custom scheme", [][2]string{{"Content-Security-Policy", "frame-ancestors *"}}, mac, false},
		{"CSP wildcard subdomain", [][2]string{{"Content-Security-Policy", "frame-ancestors *.localhost"}}, win, true},
		{"CSP port must match", [][2]string{{"Content-Security-Policy", "frame-ancestors http://wails.localhost:99"}}, win, false},
		{"CSP beats XFO", [][2]string{{"Content-Security-Policy", "frame-ancestors http://wails.localhost"}, {"X-Frame-Options", "DENY"}}, win, true},
		{"CSP without frame-ancestors leaves XFO in charge", [][2]string{{"Content-Security-Policy", "default-src 'self'"}, {"X-Frame-Options", "DENY"}}, win, false},
		{"two policies must both allow", [][2]string{{"Content-Security-Policy", "frame-ancestors http://wails.localhost"}, {"Content-Security-Policy", "frame-ancestors 'none'"}}, win, false},
		{"directive name is case-insensitive", [][2]string{{"Content-Security-Policy", "Frame-Ancestors http://wails.localhost"}}, win, true},
		{"report-only policies do not enforce", [][2]string{{"Content-Security-Policy-Report-Only", "frame-ancestors 'none'"}}, win, true},
		{"an empty source list blocks", [][2]string{{"Content-Security-Policy", "frame-ancestors"}}, win, false},
	}
	for _, tt := range tests {
		h := http.Header{}
		for _, kv := range tt.headers {
			h.Add(kv[0], kv[1])
		}
		got, note := AllowsFraming(h, tt.origin)
		if got != tt.want {
			t.Errorf("%s: allowed = %v, want %v (%s)", tt.name, got, tt.want, note)
		}
		if !got && note == "" {
			t.Errorf("%s: a block must say which header does it", tt.name)
		}
	}
}

func TestShellOriginsAreWhatTheDesktopWindowUses(t *testing.T) {
	// The web mode's -allow-desktop-app option lists these; a typo here would
	// silently leave the desktop app unable to frame the server.
	want := map[string]bool{"http://wails.localhost": true, "wails://wails": true}
	for _, o := range ShellOrigins {
		if !want[o] {
			t.Errorf("unexpected shell origin %q", o)
		}
		delete(want, o)
	}
	if len(want) != 0 {
		t.Errorf("missing shell origins: %v", want)
	}
}

func TestWantsLocal(t *testing.T) {
	for _, args := range [][]string{{"--local"}, {"--LOCAL"}, {"x", "-local"}, {"/local"}} {
		if !WantsLocal(args) {
			t.Errorf("%v should ask for this computer", args)
		}
	}
	for _, args := range [][]string{nil, {}, {"--locale"}, {"local"}, {"--remote"}} {
		if WantsLocal(args) {
			t.Errorf("%v must not", args)
		}
	}
}

func TestWindowTitleNamesTheServerAndTheWayBack(t *testing.T) {
	if got := WindowTitle(Info{Scope: ScopeLocal, LocalAllowed: true}); got != "gameshell-deploy" {
		t.Errorf("local title = %q", got)
	}
	servers := []settings.Server{{ID: "a", Name: "Home", URL: "https://home.example"}}
	info := Info{Scope: "a", Servers: servers, LocalAllowed: true}
	got := WindowTitle(info)
	if !strings.Contains(got, "Home") || !strings.Contains(got, HomeShortcutLabel) {
		t.Errorf("server title = %q", got)
	}
	if strings.Contains(got, "http") {
		t.Errorf("the title must not carry the address: %q", got)
	}
	// With this computer hidden the title does not promise a way back it lacks.
	hidden := WindowTitle(Info{Scope: "a", Servers: servers})
	if !strings.Contains(hidden, "Home") || strings.Contains(hidden, HomeShortcutLabel) {
		t.Errorf("title with this computer hidden = %q", hidden)
	}
}

func TestBackHelpMentionsEveryWayBack(t *testing.T) {
	shown := BackHelp(Info{LocalAllowed: true})
	for _, want := range []string{HomeShortcutLabel, "Deploy server", "This computer", LocalFlag} {
		if !strings.Contains(shown, want) {
			t.Errorf("help text lacks %q", want)
		}
	}
	hidden := BackHelp(Info{})
	for _, want := range []string{HomeShortcutLabel, "Use this computer as fallback", FallbackLabel, LocalFlag, "File Shuttle"} {
		if !strings.Contains(hidden, want) {
			t.Errorf("help text with this computer hidden lacks %q", want)
		}
	}
}
