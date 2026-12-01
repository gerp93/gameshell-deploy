package connection

import (
	"strings"
	"testing"

	"gameshell-deploy-gui/settings"
)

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
	if got := WindowTitle(Info{Scope: ScopeLocal}); got != "gameshell-deploy" {
		t.Errorf("local title = %q", got)
	}
	info := Info{Scope: "a", Servers: []settings.Server{{ID: "a", Name: "Home", URL: "https://home.example"}}}
	got := WindowTitle(info)
	if !strings.Contains(got, "Home") || !strings.Contains(got, HomeShortcutLabel) {
		t.Errorf("server title = %q", got)
	}
	if strings.Contains(got, "http") {
		t.Errorf("the title must not carry the address: %q", got)
	}
}

func TestBackHelpMentionsEveryWayBack(t *testing.T) {
	for _, want := range []string{HomeShortcutLabel, "Deploy server", "This computer", LocalFlag} {
		if !strings.Contains(BackHelp, want) {
			t.Errorf("help text lacks %q", want)
		}
	}
}

// The script is one piece of JavaScript the page runs again and again, so it must
// not be able to throw on a second run or without a body, and must not run on a
// page of another origin. These are cheap string checks; browser_test.go runs it
// in a real browser.
func TestGuardScriptShape(t *testing.T) {
	info := Info{Scope: "a", Servers: []settings.Server{{ID: "a", Name: "Home", URL: "https://home.example:8101"}}}
	js := GuardScript(info, "http://wails.localhost")
	for _, want := range []string{
		`location.origin!==remote`,                // does nothing on any other page
		`window.__gsdGuard.update`,                // re-runs only refresh
		`MutationObserver`,                        // re-adds the switcher when the page removes it
		`history[k]`,                              // single-page route changes
		`document.body||document.documentElement`, // works before <body> exists
		`go("local")`,                             // the one-click way home
	} {
		if !strings.Contains(js, want) {
			t.Errorf("guard script lacks %q", want)
		}
	}
	// A server name that looks like markup or script never breaks out of the literal.
	evil := Info{Scope: "a", Servers: []settings.Server{{ID: "a", Name: `</script><b>"x`, URL: "https://home.example"}}}
	if strings.Contains(GuardScript(evil, "http://wails.localhost"), `</script>`) {
		t.Error("server name must be escaped inside the script")
	}
}
