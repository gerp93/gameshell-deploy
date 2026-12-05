// Package web serves the gameshell-deploy frontend to a browser and exposes
// the backend's methods to it over HTTP: the headless counterpart of the Wails
// desktop shell, for running on a server with no display.
//
// The wire format mirrors how Wails calls Go: POST /api/<Method> with a JSON
// array of the method's arguments answers with the JSON result (or
// {"error": "..."}), and GET /api/events is a Server-Sent Events stream of the
// script log/exit events Wails would have emitted.
//
// The server is meant to sit behind `tailscale serve`, which authenticates the
// caller and tells us who it is in the Tailscale-User-Login header. Every
// request must carry an allowed login (see Access). Nothing here ever sends CORS
// headers, mutating calls must be same-origin JSON, and nothing logs request
// bodies or query strings.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
)

func init() {
	// The app manifest is not in Go's built-in table, and browsers want this type.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// LoginHeader is set by `tailscale serve` to the authenticated user's login
// (their email-style name). A client that did not come through it has none.
const LoginHeader = "Tailscale-User-Login"

// maxBody caps a request body. The largest legitimate one is a deploy.conf.
const maxBody = 1 << 20

// WebMetaName is the <meta> tag the server adds to index.html so the frontend
// knows it is running in a browser rather than inside the desktop shell.
const WebMetaName = "gsd-web"

// Config configures a Server.
type Config struct {
	// API is the object whose exported methods are served (a *backend.App).
	API any
	// Hub carries the events API publishes. Required.
	Hub *Hub
	// Assets is the built frontend (the contents of frontend/dist).
	Assets fs.FS
	// AllowedLogins are the Tailscale logins allowed in. Required, non-empty.
	AllowedLogins []string
	// FrameAncestors are origins whose pages may show this UI in a frame, such as
	// the desktop app's window (it draws the deploy server's UI under its own scope
	// bar). Empty (the default) forbids framing altogether. Each must be an origin
	// ("http://wails.localhost"), not a pattern. Everything else about who may use
	// the server (the Tailscale login check) is unchanged.
	FrameAncestors []string
	// Logger receives one line per request (method, path, status, login — never
	// a body or query string). Nil discards.
	Logger *log.Logger
}

// Server is the http.Handler for the web front end.
type Server struct {
	cfg     Config
	allowed map[string]struct{}
	methods map[string]reflect.Method
	api     reflect.Value
	index   []byte
	// frameAncestors is the frame-ancestors source list: 'none' or the allowed origins.
	frameAncestors string
	static         http.Handler
	mux            *http.ServeMux
}

// New builds a Server.
func New(cfg Config) (*Server, error) {
	if cfg.API == nil || cfg.Hub == nil || cfg.Assets == nil {
		return nil, errors.New("web: API, Hub and Assets are required")
	}
	allowed := map[string]struct{}{}
	for _, login := range cfg.AllowedLogins {
		if login = strings.ToLower(strings.TrimSpace(login)); login != "" {
			allowed[login] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil, errors.New("web: at least one allowed Tailscale login is required")
	}

	s := &Server{cfg: cfg, allowed: allowed, methods: map[string]reflect.Method{}, api: reflect.ValueOf(cfg.API), frameAncestors: "'none'"}
	var origins []string
	for _, o := range cfg.FrameAncestors {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		if strings.ContainsAny(o, " ;,'\"") || !strings.Contains(o, "://") || strings.ContainsAny(o[strings.Index(o, "://")+3:], "/*?#") {
			return nil, fmt.Errorf("web: frame ancestor %q must be a plain origin such as http://wails.localhost", o)
		}
		origins = append(origins, o)
	}
	if len(origins) > 0 {
		s.frameAncestors = strings.Join(origins, " ")
	}
	t := s.api.Type()
	for i := 0; i < t.NumMethod(); i++ {
		m := t.Method(i)
		if m.Name == "ForLogin" {
			continue // how the server hands the caller's login on, not part of the API
		}
		s.methods[m.Name] = m
	}

	raw, err := fs.ReadFile(cfg.Assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("web: the frontend has not been built (no index.html): %w", err)
	}
	s.index = injectWebMeta(raw)
	s.static = http.FileServer(http.FS(cfg.Assets))

	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/api/events", s.handleEvents)
	s.mux.HandleFunc("/api/", s.handleCall)
	s.mux.HandleFunc("/", s.handleStatic)
	return s, nil
}

// injectWebMeta adds the <meta name="gsd-web"> marker to index.html's <head>.
func injectWebMeta(index []byte) []byte {
	tag := []byte(`<meta name="` + WebMetaName + `" content="1" />`)
	if i := bytes.Index(index, []byte("<head>")); i >= 0 {
		i += len("<head>")
		return append(append(append([]byte(nil), index[:i]...), tag...), index[i:]...)
	}
	return append(tag, index...)
}

// ServeHTTP checks who is asking, then routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	login := strings.TrimSpace(r.Header.Get(LoginHeader))
	defer func() {
		if s.cfg.Logger != nil {
			// Path only: bodies hold secrets-adjacent data, queries could too.
			s.cfg.Logger.Printf("%s %s %d login=%q", r.Method, r.URL.Path, rec.status, login)
		}
	}()

	h := rec.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors "+s.frameAncestors+"; base-uri 'none'; form-action 'none'")
	if s.frameAncestors == "'none'" {
		// Browsers that ignore frame-ancestors still refuse framing. Left out when
		// framing is allowed: X-Frame-Options cannot name an origin.
		h.Set("X-Frame-Options", "DENY")
	}

	if r.URL.Path != "/healthz" && !s.loginAllowed(login) {
		http.Error(rec, "forbidden: this service only answers requests that tailscale serve forwards for an allowed login", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(rec, r)
}

func (s *Server) loginAllowed(login string) bool {
	if login == "" {
		return false
	}
	_, ok := s.allowed[strings.ToLower(login)]
	return ok
}

// sameOrigin reports whether the browser says this request comes from the page
// this server served. Browsers always send Origin on cross-origin and on POST
// requests; non-browser clients that omit it are not a CSRF concern, since a
// CSRF request is by definition made by a browser.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false // includes the literal "null" origin
	}
	return strings.EqualFold(u.Host, r.Host)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush keeps Server-Sent Events streaming through the recorder.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, "ok\n")
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			_, _ = w.Write(s.index)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		// Vite names these by content hash.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	s.static.ServeHTTP(w, r)
}

type callError struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// LoginScoped is implemented by an API that wants to know who is asking:
// ForLogin returns the value to call the method on for one request (it must be
// the same type as the API itself, and is not itself served).
type LoginScoped interface {
	ForLogin(login string) any
}

// handleCall runs one backend method: POST /api/<Method> with a JSON array of
// its arguments.
func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Both of these are what make a cross-site request fail: a form post cannot
	// send application/json, and a script from another origin would need a CORS
	// preflight, which is never granted.
	if mt := strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]); !strings.EqualFold(mt, "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, callError{"requests must be application/json"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, callError{"cross-origin requests are refused"})
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/api/")
	m, ok := s.methods[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, callError{"unknown method " + strconv.Quote(name)})
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, callError{"request body too large"})
		return
	}
	var rawArgs []json.RawMessage
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &rawArgs); err != nil {
			writeJSON(w, http.StatusBadRequest, callError{"body must be a JSON array of arguments"})
			return
		}
	}
	mt := m.Type
	if len(rawArgs) != mt.NumIn()-1 {
		writeJSON(w, http.StatusBadRequest, callError{fmt.Sprintf("%s takes %d argument(s), got %d", name, mt.NumIn()-1, len(rawArgs))})
		return
	}
	in := make([]reflect.Value, 0, mt.NumIn())
	recv := s.api
	if ls, ok := s.cfg.API.(LoginScoped); ok {
		// The backend learns who is asking, so it can name them in a refusal.
		if scoped := reflect.ValueOf(ls.ForLogin(strings.TrimSpace(r.Header.Get(LoginHeader)))); scoped.Type() == s.api.Type() {
			recv = scoped
		}
	}
	in = append(in, recv)
	for i, raw := range rawArgs {
		p := reflect.New(mt.In(i + 1))
		if err := json.Unmarshal(raw, p.Interface()); err != nil {
			writeJSON(w, http.StatusBadRequest, callError{fmt.Sprintf("argument %d of %s: %v", i+1, name, err)})
			return
		}
		in = append(in, p.Elem())
	}

	out := m.Func.Call(in)

	errorType := reflect.TypeOf((*error)(nil)).Elem()
	var result any
	for _, v := range out {
		if v.Type().Implements(errorType) && v.Type().Kind() == reflect.Interface {
			if !v.IsNil() {
				// 500, not 4xx: the call was well-formed and the backend said no.
				writeJSON(w, http.StatusInternalServerError, callError{v.Interface().(error).Error()})
				return
			}
			continue
		}
		result = v.Interface()
	}
	writeJSON(w, http.StatusOK, result)
}

// handleEvents is the Server-Sent Events stream of backend events. A browser
// that reconnects sends Last-Event-ID and is replayed what it missed.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-origin requests are refused", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	var afterID uint64
	last := r.Header.Get("Last-Event-ID")
	resume := false
	if last != "" {
		if n, err := strconv.ParseUint(last, 10, 64); err == nil {
			afterID, resume = n, true
		}
	}
	replay, ch, cancel := s.cfg.Hub.Subscribe(afterID, !resume)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "retry: 2000\n\n")
	flusher.Flush()

	write := func(ev Event) bool {
		var err error
		if ev.ID == 0 {
			// Not a numbered event (the runs snapshot): no id, so a reconnect
			// still resumes from the last real one.
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, ev.Data)
		} else {
			_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Name, ev.Data)
		}
		return err == nil
	}
	for _, ev := range replay {
		if !write(ev) {
			return
		}
	}
	flusher.Flush()

	// Idle connections get a comment now and then so proxies do not time them out.
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return // fell too far behind; the browser reconnects and replays
			}
			if !write(ev) {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
