package connection

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"gameshell-deploy-gui/settings"
)

// Prefix of the few paths the desktop shell answers itself, on the app's own
// origin, ahead of the bundled UI. The connecting page uses them; so does the
// link guard injected into the Holocron page.
const apiPrefix = "/__holocron/"

// Info is what the frontend and the menu need to know.
type Info struct {
	Mode        string `json:"mode"`
	HolocronURL string `json:"holocronURL"`
	DefaultURL  string `json:"defaultURL"`
}

// Config wires a Shell to its surroundings. Everything but OpenExternal has a
// working default; tests replace them.
type Config struct {
	// AppBase is the app's own origin as the webview sees it, e.g.
	// "http://wails.localhost". The link guard sends its requests there.
	AppBase string
	// OpenExternal hands an http(s) address to the default browser.
	OpenExternal func(rawURL string)
	// Probe checks the Holocron is reachable. Default: the package's Probe.
	Probe func(ctx context.Context, rawURL string) error
	// Load and Save read and write the persisted settings. Default: package settings.
	Load func() (settings.Settings, error)
	Save func(settings.Settings) error
}

// Shell holds the current connection choice and serves the desktop-only
// endpoints. It is safe for concurrent use.
type Shell struct {
	cfg Config

	mu           sync.Mutex
	mode         string
	holocronURL  string
	remoteActive bool // the window was sent to the Holocron and not yet brought back
}

// New reads the remembered choice. A damaged or unreadable settings file, or a
// stored address that no longer parses, falls back to this computer / the
// default address instead of stopping the app from starting.
func New(cfg Config) *Shell {
	if cfg.Probe == nil {
		cfg.Probe = Probe
	}
	if cfg.Load == nil {
		cfg.Load = settings.Load
	}
	if cfg.Save == nil {
		cfg.Save = settings.Save
	}
	if cfg.OpenExternal == nil {
		cfg.OpenExternal = func(string) {}
	}
	s := &Shell{cfg: cfg, mode: ModeLocal, holocronURL: DefaultHolocronURL}
	if st, err := cfg.Load(); err == nil {
		s.mode = NormalizeMode(st.Connection)
		if u, err := NormalizeURL(st.HolocronURL); err == nil {
			s.holocronURL = u
		}
	}
	return s
}

// Info reports the current choice.
func (s *Shell) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

// Mode is the current mode.
func (s *Shell) Mode() string { return s.Info().Mode }

// Set switches mode and, when rawURL is not empty, the Holocron address, and
// remembers them. The other settings in the file are left as they are. With no
// address entered, the Holocron mode uses the last entered one, else
// DefaultHolocronURL.
func (s *Shell) Set(mode, rawURL string) (Info, error) {
	mode = NormalizeMode(mode)
	newURL := ""
	if rawURL != "" {
		u, err := NormalizeURL(rawURL)
		if err != nil {
			return s.Info(), err
		}
		newURL = u
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.cfg.Load()
	if err != nil {
		return s.infoLocked(), err
	}
	// Only an address the user entered is written down: someone who never uses
	// the Holocron never gets one in their settings file.
	st.Connection = mode
	if newURL != "" {
		st.HolocronURL = newURL
	}
	if err := s.cfg.Save(st); err != nil {
		return s.infoLocked(), err
	}
	s.mode = mode
	if newURL != "" {
		s.holocronURL = newURL
	}
	if mode != ModeHolocron {
		s.remoteActive = false
	}
	return s.infoLocked(), nil
}

func (s *Shell) infoLocked() Info {
	return Info{Mode: s.mode, HolocronURL: s.holocronURL, DefaultURL: DefaultHolocronURL}
}

// RemoteActive reports whether the window is currently on the Holocron's own page.
func (s *Shell) RemoteActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteActive
}

func (s *Shell) setRemote(active bool) {
	s.mu.Lock()
	s.remoteActive = active
	s.mu.Unlock()
}

// CheckRemote re-probes the Holocron when the window is on its page. A failure
// means the page the window landed on is the browser's error page; the caller
// sends the window back to the app, which shows the retrying page. It reports
// whether that is needed.
func (s *Shell) CheckRemote(ctx context.Context) (needsFallback bool) {
	info := s.Info()
	if info.Mode != ModeHolocron || !s.RemoteActive() {
		return false
	}
	if err := s.cfg.Probe(ctx, info.HolocronURL); err != nil {
		s.setRemote(false)
		return true
	}
	return false
}

// Middleware answers the shell's own paths and, in Holocron mode, puts the
// connecting page in place of the bundled UI. Everything else is the bundled UI.
func (s *Shell) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case len(path) >= len(apiPrefix) && path[:len(apiPrefix)] == apiPrefix:
			s.serveAPI(w, r, path[len(apiPrefix):])
		case path == "/" || path == "/index.html":
			// The start page differs by mode and the mode changes while the app
			// runs, so it must never be served from the webview's cache.
			w.Header().Set("Cache-Control", "no-store")
			if s.Mode() == ModeHolocron {
				s.setRemote(false)
				info := s.Info()
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(ConnectingPage(info.HolocronURL, info.DefaultURL)))
				return
			}
			next.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Shell) serveAPI(w http.ResponseWriter, r *http.Request, name string) {
	switch name {
	case "probe": // the connecting page asks whether the Holocron answers yet
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		info := s.Info()
		if info.Mode != ModeHolocron {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "not connected to a server"})
			return
		}
		if err := s.cfg.Probe(r.Context(), info.HolocronURL); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "url": info.HolocronURL})
			return
		}
		s.setRemote(true)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": info.HolocronURL})
	case "local": // "use this computer" button on the connecting page
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if _, err := s.Set(ModeLocal, ""); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "url": // "change address" on the connecting page
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad request"})
			return
		}
		info, err := s.Set(ModeHolocron, body.URL)
		if err != nil {
			status := http.StatusInternalServerError
			var addrErr *AddressError
			if errors.As(err, &addrErr) {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": info.HolocronURL})
	case "open": // the link guard sends links that leave the Holocron to the default browser
		target := r.URL.Query().Get("u")
		if !s.RemoteActive() || !IsWebURL(target) {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		s.cfg.OpenExternal(target)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// GuardScript is the script to run in the Holocron's page once it has loaded
// (see the package-level GuardScript), for the current address.
func (s *Shell) GuardScript() string {
	return GuardScript(s.Info().HolocronURL, s.cfg.AppBase)
}
