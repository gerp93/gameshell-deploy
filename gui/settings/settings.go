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
	// Servers are the saved servers whose hosted web UI the desktop window can
	// show instead of running here (see package connection). None of it is a
	// secret; the server checks the caller's identity itself.
	Servers []Server `json:"servers,omitempty"`
	// ActiveScope is what the desktop window shows: "" or "local" for this
	// computer (the bundled UI driving the scripts here), or the ID of one of
	// Servers. An ID that is not in Servers means this computer.
	ActiveScope string `json:"activeScope,omitempty"`
	// LastServer is the ID of the saved server last chosen, kept when the window
	// is switched to this computer, so that the app can open on it again once
	// this computer is hidden. An ID that is not in Servers means the first one.
	LastServer string `json:"lastServer,omitempty"`
	// AllowLocalFallback is the "also allow deploying from this computer
	// (fallback)" checkbox. Once at least one server is saved, this computer is
	// hidden from the scope bar unless this is on; with no server it is always the
	// scope and this has no effect.
	AllowLocalFallback bool `json:"allowLocalFallback,omitempty"`
	// Connection and HolocronURL are the single-server setting of v0.1.37
	// ("holocron" / the web UI's address). They are only read, to migrate to
	// Servers and ActiveScope on the first change; package connection clears
	// them when it saves.
	Connection  string `json:"connection"`
	HolocronURL string `json:"holocronURL"`
}

// Server is one saved server: a stable ID, the name shown in the UI, and the
// address of its web UI.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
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

// Dir is the folder settings.json lives in: the SetDir override, else the
// per-user config folder. Other per-install state that belongs next to it (the
// web server's reaper log) goes here too.
func Dir() (string, error) {
	p, err := path()
	if err != nil {
		return "", err
	}
	return filepath.Dir(p), nil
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
