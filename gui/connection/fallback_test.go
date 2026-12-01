package connection

import (
	"errors"
	"testing"

	"gameshell-deploy-gui/settings"
)

// The visibility rule: "This computer" is a scope when no server is saved, and
// once one is only while the fallback setting is on (or for a --local run).
func TestLocalAllowedRule(t *testing.T) {
	one := []settings.Server{{ID: "a"}}
	for _, tc := range []struct {
		name    string
		servers []settings.Server
		allow   bool
		forced  bool
		want    bool
	}{
		{"no server: standalone", nil, false, false, true},
		{"no server, setting on", nil, true, false, true},
		{"server saved: hidden", one, false, false, false},
		{"server saved, fallback on", one, true, false, true},
		{"server saved, --local run", one, false, true, true},
	} {
		if got := localAllowed(tc.servers, tc.allow, tc.forced); got != tc.want {
			t.Errorf("%s: localAllowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestResolveScope(t *testing.T) {
	two := []settings.Server{{ID: "a"}, {ID: "b"}}
	for _, tc := range []struct {
		name          string
		servers       []settings.Server
		active, last  string
		allow, forced bool
		want          string
	}{
		{"no server", nil, "", "", false, false, ScopeLocal},
		{"no server, stale active id", nil, "gone", "gone", false, false, ScopeLocal},
		{"hidden: last-used server", two, "", "b", false, false, "b"},
		{"hidden: no last-used means the first", two, "", "", false, false, "a"},
		{"hidden: stale last-used means the first", two, "", "gone", false, false, "a"},
		{"hidden: stale active id", two, "gone", "b", false, false, "b"},
		{"a chosen server stays", two, "b", "a", false, false, "b"},
		{"fallback on, this computer chosen", two, "", "b", true, false, ScopeLocal},
		{"fallback on, a server chosen", two, "b", "b", true, false, "b"},
		{"--local run", two, "", "b", false, true, ScopeLocal},
	} {
		if got := resolveScope(tc.servers, tc.active, tc.last, tc.allow, tc.forced); got != tc.want {
			t.Errorf("%s: scope = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStandaloneIsUnchangedWithoutAServer(t *testing.T) {
	info := newRig(settings.Settings{}).shell.Info()
	if !info.LocalAllowed || !info.Local() || info.AllowLocalFallback {
		t.Errorf("no server: this computer is the default and only scope: %+v", info)
	}
}

func TestSavedServerHidesThisComputerAndOpensOnLastUsed(t *testing.T) {
	// A settings file as written before this setting existed, with a server and
	// this computer remembered as the scope.
	r := newRig(settings.Settings{Servers: twoServers().Servers})
	info := r.shell.Info()
	if info.LocalAllowed || info.Local() || info.Scope != "a" || info.AllowLocalFallback {
		t.Errorf("hidden by default, opening on the first server: %+v", info)
	}
	if _, err := r.shell.Select("b"); err != nil {
		t.Fatal(err)
	}
	if got := New(Config{Load: r.store.load, Save: r.store.save}).Info(); got.Scope != "b" || got.LocalAllowed {
		t.Errorf("a new start opens on the last-used server: %+v", got)
	}
	if body := r.do("GET", "/", "").Header().Get("Content-Security-Policy"); body != "frame-src https://work.example" {
		t.Errorf("the hidden scope frames the server: %q", body)
	}
}

func TestSelectLocalNeedsTheFallback(t *testing.T) {
	r := newRig(twoServers())
	if _, err := r.shell.Select(ScopeLocal); err == nil || r.shell.Scope() != "a" || r.store.saves != 0 {
		t.Errorf("this computer is refused while hidden, and nothing changes: %v, %q", err, r.shell.Scope())
	}
	info, err := r.shell.SetLocalFallback(true)
	if err != nil || !info.AllowLocalFallback || !info.LocalAllowed || info.Scope != "a" {
		t.Fatalf("ticking the box shows this computer without moving the window: %+v, %v", info, err)
	}
	if !r.store.st.AllowLocalFallback || r.store.st.Theme != "neon" || len(r.store.st.Servers) != 2 {
		t.Errorf("the setting is stored with the rest kept: %+v", r.store.st)
	}
	if info, err := r.shell.Select(ScopeLocal); err != nil || !info.Local() || info.Scope != ScopeLocal {
		t.Errorf("this computer works as today: %+v, %v", info, err)
	}
	// It is remembered across launches.
	if got := New(Config{Load: r.store.load, Save: r.store.save}).Info(); !got.Local() || !got.LocalAllowed {
		t.Errorf("restart: %+v", got)
	}
	if csp := r.do("GET", "/", "").Header().Get("Content-Security-Policy"); csp != "frame-src 'none'" {
		t.Errorf("this computer frames nothing: %q", csp)
	}
}

func TestUntickingMovesOffThisComputerToTheLastServer(t *testing.T) {
	r := newRig(twoServers())
	r.shell.Select("b")
	r.shell.SetLocalFallback(true)
	r.shell.Select(ScopeLocal)
	info, err := r.shell.SetLocalFallback(false)
	if err != nil || info.LocalAllowed || info.Scope != "b" {
		t.Errorf("unticking while on this computer goes to the last-used server: %+v, %v", info, err)
	}
}

func TestSetLocalFallbackFailedSaveChangesNothing(t *testing.T) {
	r := newRig(twoServers())
	r.store.saveErr = errors.New("disk full")
	if _, err := r.shell.SetLocalFallback(true); err == nil || r.shell.Info().LocalAllowed {
		t.Error("a failed save must not show this computer")
	}
}

func TestRemovingTheLastServerRestoresStandalone(t *testing.T) {
	r := newRig(twoServers())
	r.shell.SetLocalFallback(true)
	r.shell.RemoveServer("a")
	info, err := r.shell.RemoveServer("b")
	if err != nil || !info.LocalAllowed || !info.Local() || len(info.Servers) != 0 {
		t.Fatalf("no server left: this computer is the scope again: %+v, %v", info, err)
	}
	if info.AllowLocalFallback || r.store.st.AllowLocalFallback || r.store.st.LastServer != "" {
		t.Errorf("the fallback setting starts over with the next server: %+v / %+v", info, r.store.st)
	}
	// And a server added later starts hidden, the default.
	if info, err := r.shell.AddServer("New", "https://new.example"); err != nil || info.LocalAllowed {
		t.Errorf("a new first server hides this computer: %+v, %v", info, err)
	}
}

func TestRemovingTheShownServerMovesToAnotherNotThisComputer(t *testing.T) {
	r := newRig(twoServers())
	info, err := r.shell.RemoveServer("a")
	if err != nil || info.Scope != "b" || info.LocalAllowed {
		t.Errorf("hidden: the window moves to the remaining server: %+v, %v", info, err)
	}
}

func TestAddingTheFirstServerHidesThisComputer(t *testing.T) {
	r := newRig(settings.Settings{})
	info, err := r.shell.AddServer("Home", "https://home.example")
	if err != nil || info.LocalAllowed || info.Local() || info.Scope != r.store.st.LastServer || info.Scope == "" {
		t.Errorf("%+v, %v", info, err)
	}
}

// --local still opens this computer for that run while a server hides it, and
// does not turn the setting on.
func TestForceLocalIsForThatRun(t *testing.T) {
	r := newRig(twoServers())
	info, err := r.shell.ForceLocal()
	if err != nil || !info.Local() || !info.LocalAllowed {
		t.Fatalf("--local opens this computer and shows it in the bar: %+v, %v", info, err)
	}
	if info.AllowLocalFallback || r.store.st.AllowLocalFallback {
		t.Error("--local must not tick the fallback setting")
	}
	if csp := r.do("GET", "/", "").Header().Get("Content-Security-Policy"); csp != "frame-src 'none'" {
		t.Errorf("csp = %q", csp)
	}
	// The next start is back to the rule.
	if got := New(Config{Load: r.store.load, Save: r.store.save}).Info(); got.Local() || got.LocalAllowed || got.Scope != "a" {
		t.Errorf("next start: %+v", got)
	}
	// Choosing a server ends the run's exception.
	if info, err := r.shell.Select("b"); err != nil || info.LocalAllowed {
		t.Errorf("after choosing a server: %+v, %v", info, err)
	}
	if _, err := r.shell.Select(ScopeLocal); err == nil {
		t.Error("this computer is hidden again")
	}
}

func TestForceLocalStillStartsWhenSavingFails(t *testing.T) {
	r := newRig(twoServers())
	r.store.saveErr = errors.New("disk full")
	info, err := r.shell.ForceLocal()
	if err == nil || !info.Local() || !r.shell.Info().Local() {
		t.Errorf("a failed save still starts on this computer: %+v, %v", info, err)
	}
}

func TestForceLocalWithNoServerIsPlainLocal(t *testing.T) {
	r := newRig(settings.Settings{})
	if info, err := r.shell.ForceLocal(); err != nil || !info.Local() || len(info.Servers) != 0 {
		t.Errorf("%+v, %v", info, err)
	}
}

func TestTurningTheFallbackOffEndsAForcedRun(t *testing.T) {
	r := newRig(twoServers())
	r.shell.ForceLocal()
	if info, err := r.shell.SetLocalFallback(false); err != nil || info.LocalAllowed || info.Local() {
		t.Errorf("%+v, %v", info, err)
	}
}
