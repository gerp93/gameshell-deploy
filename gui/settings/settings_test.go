package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRoundTripKeepsServersAndActiveScope(t *testing.T) {
	SetDir(t.TempDir())
	t.Cleanup(func() { SetDir("") })

	got, err := Load()
	if err != nil || !reflect.DeepEqual(got, Settings{}) {
		t.Fatalf("fresh install: %+v, %v", got, err)
	}
	if len(got.Servers) != 0 || got.ActiveScope != "" || got.Connection != "" || got.HolocronURL != "" {
		t.Error("a fresh install must have no servers and no connection choice")
	}

	want := Settings{
		LastAppName: "g",
		Theme:       "neon",
		Servers: []Server{
			{ID: "s1", Name: "Home", URL: "https://home.example:8101"},
			{ID: "s2", Name: "Work", URL: "https://work.example"},
		},
		ActiveScope: "s2",
	}
	if err := Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("round trip: %+v, %v", got, err)
	}
}

func TestEmptyServerListIsNotWritten(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	t.Cleanup(func() { SetDir("") })
	if err := Save(Settings{Theme: "neon"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "servers") || strings.Contains(string(data), "activeScope") {
		t.Errorf("someone who never saved a server must not get server keys in the file: %s", data)
	}
}

func TestOldSettingsFilesStillLoad(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	t.Cleanup(func() { SetDir("") })

	// Before any connection option existed.
	old := `{"lastAppName":"card-judge","theme":"hacker","rememberSecrets":true}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.LastAppName != "card-judge" || !got.RememberSecrets || len(got.Servers) != 0 || got.ActiveScope != "" || got.Connection != "" || got.HolocronURL != "" || got.AllowLocalFallback || got.LastServer != "" {
		t.Errorf("an existing install must keep its settings and stay on this computer: %+v", got)
	}

	// v0.1.37's single-server setting still loads (package connection migrates it).
	v37 := `{"lastAppName":"g","theme":"","rememberSecrets":false,"connection":"holocron","holocronURL":"https://h.example:8101"}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(v37), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load()
	if err != nil || got.Connection != "holocron" || got.HolocronURL != "https://h.example:8101" {
		t.Errorf("the v0.1.37 keys must still load: %+v, %v", got, err)
	}
}

func TestAllowLocalFallbackDefaultsOffAndRoundTrips(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	t.Cleanup(func() { SetDir("") })

	// Off by default, and not written while off.
	if got, err := Load(); err != nil || got.AllowLocalFallback {
		t.Fatalf("fresh install: %+v, %v", got, err)
	}
	if err := Save(Settings{Theme: "neon"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "allowLocalFallback") || strings.Contains(string(data), "lastServer") {
		t.Errorf("the default must not add keys to the file: %s", data)
	}

	want := Settings{
		Servers:            []Server{{ID: "s1", Name: "Home", URL: "https://home.example:8101"}},
		ActiveScope:        "s1",
		LastServer:         "s1",
		AllowLocalFallback: true,
	}
	if err := Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("round trip: %+v, %v", got, err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "settings.json"))
	if !strings.Contains(string(data), `"allowLocalFallback": true`) {
		t.Errorf("the key is named allowLocalFallback: %s", data)
	}
}
