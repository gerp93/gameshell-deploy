// Package connection is the desktop app's choice of scope: running on this
// computer (the bundled UI, driving the scripts here) or showing the
// gameshell-deploy web UI of one of any number of saved servers in the same
// window.
//
// While a server is the scope the window is only a window onto the web server's
// own page (cmd/web, for example behind `tailscale serve`): the bundled UI is not
// loaded, the page gets no Go bindings (Wails refuses bridge messages from any
// origin but the app's own), and nothing is stored or sent beyond the page load
// itself. The server checks the caller's identity (Tailscale), so there are no
// credentials here.
//
// This package holds everything that needs no Wails, so it is vetted and tested
// with the rest of gui/ in CI. The Wails wiring (menu, window navigation) is in
// the root package's connection.go.
package connection

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The two modes of v0.1.37's single-server setting (settings.Connection), kept
// to migrate it; ScopeLocal is the same word.
const (
	ModeLocal    = "local"
	ModeHolocron = "holocron"
)

// DefaultHolocronURL is the maintainer's own server, offered as a clearable
// suggestion (SuggestedServerName) in the Add server dialog and used to migrate a
// v0.1.37 install that never entered an address. Never a built-in server.
const DefaultHolocronURL = "https://holocron.taila417da.ts.net:8101"

// NormalizeMode maps a stored value to a known mode; anything unknown, including
// the empty default, is local.
func NormalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), ModeHolocron) {
		return ModeHolocron
	}
	return ModeLocal
}

// AddressError is a Holocron address the user has to fix, as opposed to a
// failure to save it.
type AddressError struct{ Msg string }

func (e *AddressError) Error() string { return e.Msg }

// NormalizeURL checks and tidies a Holocron address: http(s) with a host, no
// credentials, no query or fragment, no trailing slash. An empty value means the
// default.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultHolocronURL, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", &AddressError{"not a web address: " + err.Error()}
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", &AddressError{fmt.Sprintf("the address must start with https:// (or http://), not %q", u.Scheme+"://")}
	}
	if u.Hostname() == "" {
		return "", &AddressError{"the address has no host name"}
	}
	if u.User != nil {
		return "", &AddressError{"the address must not contain a user name or password"}
	}
	u.RawQuery, u.Fragment, u.RawFragment = "", "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// SameOrigin reports whether two addresses share scheme, host and port.
func SameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Scheme == "" || ua.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// Origin is scheme://host[:port] of a normalized address.
func Origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// IsWebURL reports whether raw is an absolute http(s) address, the only kind
// ever handed to the default browser.
func IsWebURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// ProbeTimeout bounds one reachability check.
const ProbeTimeout = 6 * time.Second

// Probe asks whether a server's web UI answers at rawURL. Any HTTP answer
// below 500 counts as reachable, even a refusal (403): the page itself explains
// that. No cookies, credentials or identity are sent, only a plain GET.
func Probe(ctx context.Context, rawURL string) error {
	_, err := fetchHeaders(ctx, rawURL)
	return err
}

// fetchHeaders is Probe that also returns the answer's headers.
func fetchHeaders(ctx context.Context, rawURL string) (http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gameshell-deploy-gui")
	client := &http.Client{
		// Do not follow redirects: the first answer is enough, and a redirect
		// to some other host must not be fetched on the user's behalf.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(Reason(err))
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("the server answered with HTTP %d (the web server behind it is probably down)", resp.StatusCode)
	}
	return resp.Header, nil
}

// Reason turns a transport error into one plain sentence for the unreachable page.
func Reason(err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return "It did not answer in time."
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return "It did not answer."
	}
	msg = strings.ToUpper(msg[:1]) + msg[1:]
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg
}
