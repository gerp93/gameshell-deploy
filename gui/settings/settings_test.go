package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTripKeepsConnectionChoice(t *testing.T) {
	SetDir(t.TempDir())
	t.Cleanup(func() { SetDir("") })

	got, err := Load()
	if err != nil || got != (Settings{}) {
		t.Fatalf("fresh install: %+v, %v", got, err)
	}
	if got.Connection != "" || got.HolocronURL != "" {
		t.Error("a fresh install must have no connection choice and no Holocron address")
	}

	want := Settings{LastAppName: "g", Theme: "neon", Connection: "holocron", HolocronURL: "https://h.example:8101"}
	if err := Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(); err != nil || got != want {
		t.Errorf("round trip: %+v, %v", got, err)
	}
}

func TestOldSettingsFileStillLoads(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	t.Cleanup(func() { SetDir("") })
	old := `{"lastAppName":"card-judge","theme":"hacker","rememberSecrets":true}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.LastAppName != "card-judge" || !got.RememberSecrets || got.Connection != "" || got.HolocronURL != "" {
		t.Errorf("an existing install must keep its settings and stay on this computer: %+v", got)
	}
}
