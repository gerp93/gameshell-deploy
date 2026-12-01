// Package settings persists the operator's last selected app name, UI
// theme, the "remember secrets" preference, and the desktop window's
// connection mode to a config file outside the repo tree — never any secrets.
package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Settings holds the non-secret preferences remembered between runs.
type Settings struct {
	LastAppName string `json:"lastAppName"`
	// Theme is a data-theme slug (see frontend/src/themes.css), or "" for
	// the default light/dark palette that follows the OS preference.
	Theme string `json:"theme"`
	// RememberSecrets is the Deploy/Teardown "save on this computer" checkbox.
	// The secrets themselves live in the OS keyring, not this file.
	RememberSecrets bool `json:"rememberSecrets"`
	// Connection is what the desktop window shows: "" or "local" for this
	// computer (the bundled UI driving the scripts here), "holocron" for the
	// Holocron-hosted web UI (see package connection). Neither this nor the
	// address is a secret; the Holocron checks the Tailscale identity itself.
	Connection string `json:"connection"`
	// HolocronURL is the web UI's address for Connection "holocron"; "" means
	// connection.DefaultHolocronURL.
	HolocronURL string `json:"holocronURL"`
}

var (
	dirMu       sync.RWMutex
	dirOverride string
)

// SetDir keeps settings.json directly inside dir instead of the per-user config
// folder. The web mode uses it to store state under its data directory; the
// desktop app never calls it.
func SetDir(dir string) {
	dirMu.Lock()
	defer dirMu.Unlock()
	dirOverride = dir
}

func path() (string, error) {
	dirMu.RLock()
	overrideDir := dirOverride
	dirMu.RUnlock()
	if overrideDir != "" {
		return filepath.Join(overrideDir, "settings.json"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gameshell-deploy-gui", "settings.json"), nil
}

// Load reads settings.json, returning a zero-value Settings (not an error)
// if it doesn't exist yet — e.g. on first run.
func Load() (Settings, error) {
	p, err := path()
	if err != nil {
		return Settings{}, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// Save writes settings.json, creating its parent directory if needed.
func Save(s Settings) error {
	p, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}
