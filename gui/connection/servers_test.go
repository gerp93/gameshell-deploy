package connection

import (
	"reflect"
	"strings"
	"testing"

	"gameshell-deploy-gui/settings"
)

func TestMigrateFromTheSingleServerSetting(t *testing.T) {
	cases := []struct {
		name      string
		in        settings.Settings
		wantSrv   []settings.Server
		wantScope string
	}{
		{
			name:      "connected, with an address",
			in:        settings.Settings{Connection: "holocron", HolocronURL: "https://h.example.ts.net:9/"},
			wantSrv:   []settings.Server{{ID: legacyID, Name: "h.example.ts.net", URL: "https://h.example.ts.net:9"}},
			wantScope: legacyID,
		},
		{
			name:      "connected, on the built-in default address",
			in:        settings.Settings{Connection: "Holocron"},
			wantSrv:   []settings.Server{{ID: legacyID, Name: "holocron.taila417da.ts.net", URL: DefaultHolocronURL}},
			wantScope: legacyID,
		},
		{
			name:      "connected, stored address no longer parses",
			in:        settings.Settings{Connection: "holocron", HolocronURL: "ftp://nope"},
			wantSrv:   []settings.Server{{ID: legacyID, Name: "holocron.taila417da.ts.net", URL: DefaultHolocronURL}},
			wantScope: legacyID,
		},
		{
			name:    "connected once, back on this computer: the address is kept, the scope is not",
			in:      settings.Settings{Connection: "local", HolocronURL: "https://h.example:8101"},
			wantSrv: []settings.Server{{ID: legacyID, Name: "h.example", URL: "https://h.example:8101"}},
		},
	}
	for _, c := range cases {
		st := c.in
		if !migrate(&st) {
			t.Errorf("%s: expected a migration", c.name)
			continue
		}
		if !reflect.DeepEqual(st.Servers, c.wantSrv) || st.ActiveScope != c.wantScope {
			t.Errorf("%s: got %+v scope %q, want %+v scope %q", c.name, st.Servers, st.ActiveScope, c.wantSrv, c.wantScope)
		}
		if st.Connection != "" || st.HolocronURL != "" {
			t.Errorf("%s: the old keys must be cleared once migrated: %+v", c.name, st)
		}
	}
}

func TestMigrateLeavesEverythingElseAlone(t *testing.T) {
	for name, st := range map[string]settings.Settings{
		"fresh":                    {},
		"old file, no connection":  {LastAppName: "g", Theme: "neon"},
		"explicit local":           {Connection: "local"},
		"already has servers":      {Connection: "holocron", HolocronURL: "https://old.example", Servers: []settings.Server{{ID: "a", Name: "A", URL: "https://a.example"}}},
		"already has active scope": {Connection: "holocron", HolocronURL: "https://old.example", ActiveScope: "local"},
	} {
		before := st
		if migrate(&st) || !reflect.DeepEqual(st, before) {
			t.Errorf("%s: migrate changed %+v into %+v", name, before, st)
		}
	}
}

func TestMigrationOnLoadStaysOnThisComputerOrKeepsTheConnection(t *testing.T) {
	// v0.1.37 users who were connected stay connected, on one saved server.
	r := newRig(settings.Settings{Theme: "neon", Connection: "holocron", HolocronURL: "https://h.example:9/"})
	info := r.shell.Info()
	if info.Local() || len(info.Servers) != 1 || info.Servers[0].Name != "h.example" || info.Scope != info.Servers[0].ID {
		t.Errorf("connected install: %+v", info)
	}
	if r.store.saves != 0 {
		t.Error("loading must not rewrite the settings file")
	}
	// The migrated list is written, old keys cleared, on the first change.
	if _, err := r.shell.AddServer("Work", "https://work.example"); err != nil {
		t.Fatal(err)
	}
	st := r.store.st
	if st.Connection != "" || st.HolocronURL != "" || len(st.Servers) != 2 || st.Servers[0].ID != legacyID || st.Theme != "neon" {
		t.Errorf("after the first change: %+v", st)
	}
	// Loading before and after the file was rewritten agrees on the server's id.
	again := New(Config{Load: r.store.load, Save: r.store.save})
	if again.Info().Servers[0].ID != legacyID {
		t.Errorf("stable id lost: %+v", again.Info().Servers)
	}

	// Never connected, or only ever on this computer: nothing to migrate.
	for name, st := range map[string]settings.Settings{
		"never used the option": {Theme: "neon"},
		"explicit local":        {Connection: "local"},
	} {
		info := newRig(st).shell.Info()
		if !info.Local() || len(info.Servers) != 0 {
			t.Errorf("%s: %+v", name, info)
		}
	}
	// Connected once and back on this computer: the server is kept. A saved server
	// is the main place now, so the window opens on it and this computer is hidden.
	info = newRig(settings.Settings{Connection: "local", HolocronURL: "https://h.example:8101"}).shell.Info()
	if info.Local() || len(info.Servers) != 1 || info.Scope != "legacy" || info.LocalAllowed {
		t.Errorf("kept, and now the one to open on: %+v", info)
	}
}

func TestNamesAreCleanAndUnique(t *testing.T) {
	servers := []settings.Server{{ID: "a", Name: "Home", URL: "https://a.example"}}
	if got := cleanName("  a \t b\nc  "); got != "a b c" {
		t.Errorf("cleanName = %q", got)
	}
	if got := cleanName(strings.Repeat("é", 100)); len([]rune(got)) != MaxNameLen {
		t.Errorf("long name kept %d characters", len([]rune(got)))
	}
	sv, err := checkServer(servers, "", strings.Repeat("x", 100), "https://x.example")
	if err != nil || len([]rune(sv.Name)) != MaxNameLen {
		t.Errorf("long name: %+v, %v", sv, err)
	}
	if _, err := checkServer(servers, "", "HOME", "https://x.example"); err == nil {
		t.Error("names are unique ignoring case")
	}
	if _, err := checkServer(servers, "a", "HOME", "https://a.example"); err != nil {
		t.Errorf("a server may be renamed in case only: %v", err)
	}
	var addrErr *AddressError
	if _, err := checkServer(servers, "", "", ""); err == nil || !asAddressError(err, &addrErr) {
		t.Errorf("a missing address is an error the user fixes: %v", err)
	}
}

func asAddressError(err error, target **AddressError) bool {
	e, ok := err.(*AddressError)
	if ok {
		*target = e
	}
	return ok
}
