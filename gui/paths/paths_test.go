package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGamesDirDefaultAndOverride(t *testing.T) {
	t.Cleanup(func() { _ = SetGamesDir("") })
	ops := filepath.Join("ops", "dir")
	if got := GamesDir(ops); got != filepath.Join(ops, "games") {
		t.Errorf("default = %q", got)
	}
	data := t.TempDir()
	if err := SetGamesDir(data); err != nil {
		t.Fatal(err)
	}
	if got := GamesDir(ops); got != data {
		t.Errorf("override = %q", got)
	}
	if got := GameDir(ops, "g"); got != filepath.Join(data, "g") {
		t.Errorf("GameDir = %q", got)
	}
	// The scripts read the same location from the environment.
	if os.Getenv(GamesDirEnv) != data {
		t.Errorf("%s = %q", GamesDirEnv, os.Getenv(GamesDirEnv))
	}
	if err := SetGamesDir(""); err != nil {
		t.Fatal(err)
	}
	if os.Getenv(GamesDirEnv) != "" || GamesDir(ops) != filepath.Join(ops, "games") {
		t.Errorf("clearing the override should restore the default")
	}
}
