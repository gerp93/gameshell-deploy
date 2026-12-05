package connection

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// A deploy server's web UI is shown inside the app's window, in an <iframe>
// below the app's own scope bar. A browser only draws a page in a frame when the
// page allows it: Content-Security-Policy frame-ancestors (or, where that is
// absent, X-Frame-Options). The deploy server's web mode forbids framing by
// default; the desktop app's own origin is allowed with its -allow-desktop-app
// option. Because a blocked frame is only a blank error page, the shell checks the
// server's headers up front (Check) and shows a clear message with an
// "open in your browser" button instead.

// ShellOrigins are the origins the desktop window's own page can have: Wails
// serves the bundled UI from http://wails.localhost on Windows and wails://wails
// elsewhere. A deploy server allowing the desktop app lists these as its
// frame-ancestors.
var ShellOrigins = []string{"http://wails.localhost", "wails://wails"}

// Result is what Check found out about a server.
type Result struct {
	// OK: the server answered (any answer below 500 counts, even a refusal: the
	// page itself explains that).
	OK bool `json:"ok"`
	// Error is why it did not, as one plain sentence.
	Error string `json:"error,omitempty"`
	// URL is the server's address.
	URL string `json:"url"`
	// CanFrame: the server's headers let the app's window show it in a frame.
	// Only meaningful when OK.
	CanFrame bool `json:"canFrame"`
	// FrameNote says, when CanFrame is false, which header forbids it.
	FrameNote string `json:"frameNote,omitempty"`
}

// Check asks whether the server's web UI answers at rawURL and whether it allows
// being framed by shellOrigin (the app's own origin). Like Probe it sends a plain
// GET, no cookies, credentials or identity.
func Check(ctx context.Context, rawURL, shellOrigin string) Result {
	res := Result{URL: rawURL}
	h, err := fetchHeaders(ctx, rawURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.OK = true
	res.CanFrame, res.FrameNote = AllowsFraming(h, shellOrigin)
	return res
}

// AllowsFraming reports whether a response with headers h may be shown in a
// frame of a page at shellOrigin, and when not, which header says so. It follows
// what browsers enforce: every Content-Security-Policy that has a frame-ancestors
// directive must allow the origin, and X-Frame-Options is only consulted when no
// policy has one.
func AllowsFraming(h http.Header, shellOrigin string) (bool, string) {
	found := false
	for _, policy := range h.Values("Content-Security-Policy") {
		for _, directive := range strings.Split(policy, ";") {
			fields := strings.Fields(directive)
			if len(fields) == 0 || !strings.EqualFold(fields[0], "frame-ancestors") {
				continue
			}
			found = true
			if !ancestorAllowed(fields[1:], shellOrigin) {
				return false, fmt.Sprintf("its Content-Security-Policy says %q", strings.Join(fields, " "))
			}
			break // only the first frame-ancestors of a policy counts
		}
	}
	if found {
		return true, ""
	}
	for _, v := range h.Values("X-Frame-Options") {
		for _, part := range strings.Split(v, ",") {
			switch strings.ToUpper(strings.TrimSpace(part)) {
			case "DENY", "SAMEORIGIN":
				return false, fmt.Sprintf("it sends X-Frame-Options: %s", strings.TrimSpace(part))
			}
		}
	}
	return true, ""
}

// ancestorAllowed matches origin against a frame-ancestors source list.
func ancestorAllowed(sources []string, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	for _, src := range sources {
		low := strings.ToLower(src)
		switch {
		case low == "'none'", low == "'self'", strings.HasPrefix(low, "'"):
			continue // 'self' is the server's own origin, which this is not
		case low == "*":
			// * matches network schemes only (not the app's custom scheme).
			if u.Scheme == "http" || u.Scheme == "https" {
				return true
			}
		case strings.HasSuffix(low, ":") && !strings.Contains(low, "/"):
			if strings.TrimSuffix(low, ":") == strings.ToLower(u.Scheme) {
				return true // a scheme source, e.g. https:
			}
		default:
			if hostSourceMatches(src, u) {
				return true
			}
		}
	}
	return false
}

// hostSourceMatches handles [scheme://]host[:port] sources, host possibly
// "*.example.com".
func hostSourceMatches(src string, u *url.URL) bool {
	scheme := ""
	rest := src
	if i := strings.Index(src, "://"); i >= 0 {
		scheme, rest = strings.ToLower(src[:i]), src[i+3:]
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if scheme != "" && scheme != strings.ToLower(u.Scheme) {
		return false
	}
	host, port := rest, ""
	if i := strings.LastIndex(rest, ":"); i >= 0 && !strings.Contains(rest[i:], "]") {
		host, port = rest[:i], rest[i+1:]
	}
	if port != "" && port != "*" && port != u.Port() {
		return false
	}
	if port == "" && u.Port() != "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	host = strings.ToLower(host)
	if strings.HasPrefix(host, "*.") {
		return strings.HasSuffix(h, host[1:])
	}
	return host == h
}
