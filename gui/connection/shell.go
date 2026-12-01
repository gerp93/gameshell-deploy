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
// link guard and scope switcher injected into a server's page.
const apiPrefix = "/__holocron/"

// Info is what the frontend, the menu and the injected pages need to know.
type Info struct {
	// Scope is ScopeLocal ("local") or the ID of the active saved server.
	Scope string `json:"scope"`
	// Servers are the saved servers, in the order they were added. Never nil.
	Servers []settings.Server `json:"servers"`
	// Suggested is the maintainer's server, offered (and clearable) in the Add
	// server dialog. It is not saved and never contacted unless added.
	Suggested settings.Server `json:"suggested"`
}

// Active is the saved server the window is set to show, if it shows one.
func (i Info) Active() (settings.Server, bool) { return activeServer(i.Servers, i.Scope) }

// Local reports whether the window runs on this computer.
func (i Info) Local() bool { return i.Scope == ScopeLocal }

// Config wires a Shell to its surroundings. Everything but OpenExternal has a
// working default; tests replace them.
type Config struct {
	// AppBase is the app's own origin as the webview sees it, e.g.
	// "http://wails.localhost". The link guard sends its requests there.
	AppBase string
	// OpenExternal hands an http(s) address to the default browser.
	OpenExternal func(rawURL string)
	// OnChange is called after the scope or the saved servers change through the
	// shell's own endpoints (the injected switcher, the connecting page), so the
	// native menu can be rebuilt. The bound methods rebuild it themselves.
	OnChange func()
	// Probe checks a server is reachable. Default: the package's Probe.
	Probe func(ctx context.Context, rawURL string) error
	// Load and Save read and write the persisted settings. Default: package settings.
	Load func() (settings.Settings, error)
	Save func(settings.Settings) error
}

// Shell holds the current scope and saved servers and serves the desktop-only
// endpoints. It is safe for concurrent use.
type Shell struct {
	cfg Config

	mu           sync.Mutex
	scope        string
	servers      []settings.Server
	remoteActive bool // the window was sent to a server and not yet brought back
}

// New reads the remembered choice. A damaged or unreadable settings file, or a
// stored server that no longer parses, falls back to this computer instead of
// stopping the app from starting.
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
	if cfg.OnChange == nil {
		cfg.OnChange = func() {}
	}
	s := &Shell{cfg: cfg, scope: ScopeLocal, servers: []settings.Server{}}
	if st, err := cfg.Load(); err == nil {
		s.adopt(st)
	}
	return s
}

// adopt takes the scope and servers from a settings value (migrating the
// single-server setting of v0.1.37 first). The caller holds no lock only in New.
func (s *Shell) adopt(st settings.Settings) {
	migrate(&st)
	s.servers = cleanServers(st.Servers)
	s.scope = ScopeLocal
	if _, ok := activeServer(s.servers, st.ActiveScope); ok {
		s.scope = st.ActiveScope
	}
}

// Info reports the current scope and servers.
func (s *Shell) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

func (s *Shell) infoLocked() Info {
	servers := make([]settings.Server, len(s.servers))
	copy(servers, s.servers)
	return Info{
		Scope:     s.scope,
		Servers:   servers,
		Suggested: settings.Server{Name: SuggestedServerName, URL: DefaultHolocronURL},
	}
}

// Scope is the active scope: ScopeLocal or a server ID.
func (s *Shell) Scope() string { return s.Info().Scope }

// Select makes scope the active one: ScopeLocal or the ID of a saved server.
// It remembers the choice; nothing is contacted until the window loads "/".
func (s *Shell) Select(scope string) (Info, error) {
	return s.mutate(func(st *settings.Settings, servers *[]settings.Server) error {
		if scope == "" {
			scope = ScopeLocal
		}
		if scope != ScopeLocal {
			if _, ok := activeServer(*servers, scope); !ok {
				return &AddressError{"that deploy server is not saved (any more)"}
			}
		}
		st.ActiveScope = scope
		return nil
	})
}

// AddServer saves a new server and makes it the active scope. An empty name
// becomes the address's host name.
func (s *Shell) AddServer(name, rawURL string) (Info, error) {
	return s.mutate(func(st *settings.Settings, servers *[]settings.Server) error {
		sv, err := checkServer(*servers, "", name, rawURL)
		if err != nil {
			return err
		}
		sv.ID = newID(*servers)
		*servers = append(*servers, sv)
		st.ActiveScope = sv.ID
		return nil
	})
}

// UpdateServer renames a saved server and/or changes its address.
func (s *Shell) UpdateServer(id, name, rawURL string) (Info, error) {
	return s.mutate(func(st *settings.Settings, servers *[]settings.Server) error {
		for i, old := range *servers {
			if old.ID != id {
				continue
			}
			sv, err := checkServer(*servers, id, name, rawURL)
			if err != nil {
				return err
			}
			(*servers)[i] = sv
			return nil
		}
		return &AddressError{"that deploy server is not saved (any more)"}
	})
}

// RemoveServer forgets a saved server. When it was the active scope the window
// goes back to this computer.
func (s *Shell) RemoveServer(id string) (Info, error) {
	return s.mutate(func(st *settings.Settings, servers *[]settings.Server) error {
		kept := (*servers)[:0:0]
		for _, sv := range *servers {
			if sv.ID != id {
				kept = append(kept, sv)
			}
		}
		if len(kept) == len(*servers) {
			return &AddressError{"that deploy server is not saved (any more)"}
		}
		*servers = kept
		if st.ActiveScope == id {
			st.ActiveScope = ScopeLocal
		}
		return nil
	})
}

// mutate applies one change to the persisted settings: it re-reads the file (so
// the other settings in it survive and the single-server setting is migrated),
// lets fn change the server list and active scope, saves, and only then updates
// what the shell holds in memory, so a failed save changes nothing.
func (s *Shell) mutate(fn func(st *settings.Settings, servers *[]settings.Server) error) (Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.cfg.Load()
	if err != nil {
		return s.infoLocked(), err
	}
	migrate(&st)
	servers := cleanServers(st.Servers)
	if err := fn(&st, &servers); err != nil {
		return s.infoLocked(), err
	}
	st.Servers = servers
	if len(st.Servers) == 0 {
		st.Servers = nil
	}
	if st.ActiveScope == ScopeLocal {
		st.ActiveScope = ""
	}
	if err := s.cfg.Save(st); err != nil {
		return s.infoLocked(), err
	}
	s.adopt(st)
	s.remoteActive = false
	return s.infoLocked(), nil
}

// RemoteActive reports whether the window is currently on a server's own page.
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

// CheckRemote re-probes the active server when the window is on its page. A
// failure means the page the window landed on is the browser's error page; the
// caller sends the window back to the app, which shows the retrying page. It
// reports whether that is needed.
func (s *Shell) CheckRemote(ctx context.Context) (needsFallback bool) {
	info := s.Info()
	sv, ok := info.Active()
	if !ok || !s.RemoteActive() {
		return false
	}
	if err := s.cfg.Probe(ctx, sv.URL); err != nil {
		s.setRemote(false)
		return true
	}
	return false
}

// Middleware answers the shell's own paths and, while a server is the active
// scope, puts the connecting page in place of the bundled UI. Everything else is
// the bundled UI.
func (s *Shell) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case len(path) >= len(apiPrefix) && path[:len(apiPrefix)] == apiPrefix:
			s.serveAPI(w, r, path[len(apiPrefix):])
		case path == "/" || path == "/index.html":
			// The start page differs by scope and the scope changes while the app
			// runs, so it must never be served from the webview's cache.
			w.Header().Set("Cache-Control", "no-store")
			if info := s.Info(); !info.Local() {
				s.setRemote(false)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(ConnectingPage(info)))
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

// fail answers a change that did not go through: 400 for something the user has
// to fix (a bad address or name), 500 when the settings could not be saved.
func fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var addrErr *AddressError
	if errors.As(err, &addrErr) {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"error": err.Error()})
}

func (s *Shell) serveAPI(w http.ResponseWriter, r *http.Request, name string) {
	switch name {
	case "probe": // the connecting page asks whether the active server answers yet
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		sv, ok := s.Info().Active()
		if !ok {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "not connected to a deploy server"})
			return
		}
		if err := s.cfg.Probe(r.Context(), sv.URL); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "url": sv.URL})
			return
		}
		s.setRemote(true)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": sv.URL})
	case "scope": // the connecting page's "switch to" buttons
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Scope string `json:"scope"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad request"})
			return
		}
		info, err := s.Select(body.Scope)
		if err != nil {
			fail(w, err)
			return
		}
		s.cfg.OnChange()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scope": info.Scope})
	case "url": // "change address" on the connecting page: the active server's address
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
		sv, ok := s.Info().Active()
		if !ok {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "not connected to a deploy server"})
			return
		}
		info, err := s.UpdateServer(sv.ID, sv.Name, body.URL)
		if err != nil {
			fail(w, err)
			return
		}
		s.cfg.OnChange()
		updated, _ := info.Active()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": updated.URL})
	case "switch": // the switcher injected into a server's page navigates the window here
		// Going home (this computer) is always allowed, whatever the shell thinks
		// the window shows: a way back must never be refused, and it contacts
		// nothing. Switching to another saved server can only be asked for while the
		// window really is on a server's page. Either way the window ends up on the
		// start page, which shows whatever scope is active (so a refused or stale
		// request just brings the window home to the current scope).
		w.Header().Set("Cache-Control", "no-store")
		dest := "/"
		target := r.URL.Query().Get("s")
		if target == "" {
			target = ScopeLocal
		}
		if target == ScopeLocal || s.RemoteActive() {
			if _, err := s.Select(target); err == nil {
				s.cfg.OnChange()
				if r.URL.Query().Get("manage") == "1" {
					dest = "/#manage-servers"
				}
			}
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
	case "open": // the link guard sends links that leave the server to the default browser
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

// GuardScript is the script to run in the active server's page once it has
// loaded (see the package-level GuardScript).
func (s *Shell) GuardScript() string {
	return GuardScript(s.Info(), s.cfg.AppBase)
}
