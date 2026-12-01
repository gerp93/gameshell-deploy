package connection

import (
	"context"
	"net/http"
	"sync"

	"gameshell-deploy-gui/settings"
)

// Info is what the frontend, the scope bar, the menu and the start page need to know.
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

// Config wires a Shell to its surroundings. Everything has a working default;
// tests replace them.
type Config struct {
	// AppBase is the app's own origin as the webview sees it, e.g.
	// "http://wails.localhost": the origin a deploy server must allow as a frame
	// ancestor, and the one the start page's frame-src is built against.
	AppBase string
	// Check asks whether a server answers and may be framed. Default: the
	// package's Check against AppBase.
	Check func(ctx context.Context, rawURL string) Result
	// Load and Save read and write the persisted settings. Default: package settings.
	Load func() (settings.Settings, error)
	Save func(settings.Settings) error
}

// Shell holds the current scope and saved servers and serves the desktop-only
// endpoints. It is safe for concurrent use.
type Shell struct {
	cfg Config

	mu      sync.Mutex
	scope   string
	servers []settings.Server
}

// New reads the remembered choice. A damaged or unreadable settings file, or a
// stored server that no longer parses, falls back to this computer instead of
// stopping the app from starting.
func New(cfg Config) *Shell {
	if cfg.Check == nil {
		appBase := cfg.AppBase
		cfg.Check = func(ctx context.Context, rawURL string) Result { return Check(ctx, rawURL, appBase) }
	}
	if cfg.Load == nil {
		cfg.Load = settings.Load
	}
	if cfg.Save == nil {
		cfg.Save = settings.Save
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
	return s.infoLocked(), nil
}

// Check asks whether the saved server id answers and whether it allows being
// shown in a frame by the app's window. It is the only thing that contacts a
// server, and only for the server the window is set to show.
func (s *Shell) Check(ctx context.Context, id string) Result {
	sv, ok := activeServer(s.Info().Servers, id)
	if !ok {
		return Result{Error: "that deploy server is not saved (any more)"}
	}
	return s.cfg.Check(ctx, sv.URL)
}

// Middleware puts the headers on the app's start page that tie it to the scope,
// and serves everything else from the bundled UI. The start page is the same
// bundled page in every scope: for a deploy server it draws the scope bar and
// the server's own page in a frame below it (see frontend/src/remoteApp.ts), so
// nothing is injected into the server's page and the bar cannot be lost.
func (s *Shell) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Path; p == "/" || p == "/index.html" {
			// The start page differs by scope and the scope changes while the app
			// runs, so it must never be served from the webview's cache.
			w.Header().Set("Cache-Control", "no-store")
			// The page may frame the active server and nothing else; on this
			// computer it frames nothing. (A frame-src only: no other directive
			// of the bundled UI is restricted.)
			frame := "'none'"
			if sv, ok := s.Info().Active(); ok {
				frame = Origin(sv.URL)
			}
			w.Header().Set("Content-Security-Policy", "frame-src "+frame)
		}
		next.ServeHTTP(w, r)
	})
}
