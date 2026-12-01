package connection

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"gameshell-deploy-gui/settings"
)

// ScopeLocal is the active scope that means "this computer" (the bundled UI).
// Any other scope is the ID of a saved server.
const ScopeLocal = ModeLocal

// LocalName is how the UI names the local scope. A saved server may not take it.
const LocalName = "This computer"

// SuggestedServerName and DefaultHolocronURL are the maintainer's own server,
// offered as a clearable suggestion in the Add server dialog. They are never a
// built-in server: nothing is saved or contacted until the user adds it.
const SuggestedServerName = "Holocron"

// MaxNameLen is the longest server name, in characters.
const MaxNameLen = 40

// legacyID is the ID given to the server migrated from the single-server
// setting of v0.1.37. It is fixed so that every load, before and after the
// migrated list is first saved, agrees on it.
const legacyID = "legacy"

// migrate turns the single-server setting of v0.1.37 (Connection "holocron" and
// HolocronURL) into one saved server named after its host, active if the window
// was connected, and clears the old keys. It does nothing once Servers or
// ActiveScope are set, and nothing for a settings file that never had a server
// (it stays on this computer). It reports whether it changed anything.
func migrate(st *settings.Settings) bool {
	if len(st.Servers) > 0 || st.ActiveScope != "" {
		return false
	}
	wasConnected := NormalizeMode(st.Connection) == ModeHolocron
	if !wasConnected && strings.TrimSpace(st.HolocronURL) == "" {
		return false
	}
	addr, err := NormalizeURL(st.HolocronURL) // "" means the v0.1.37 default
	if err != nil && wasConnected {
		addr, err = DefaultHolocronURL, nil // v0.1.37 fell back to the default too
	}
	if err == nil {
		st.Servers = []settings.Server{{ID: legacyID, Name: hostName(addr), URL: addr}}
		if wasConnected {
			st.ActiveScope = legacyID
		}
	}
	st.Connection, st.HolocronURL = "", ""
	return true
}

// cleanServers drops saved servers a damaged or hand-edited file made unusable
// (no ID, repeated ID, an address that no longer parses) and repairs a missing
// or repeated name, so the rest of the package can rely on the list being sound.
func cleanServers(in []settings.Server) []settings.Server {
	out := make([]settings.Server, 0, len(in))
	seenID := map[string]bool{}
	for _, sv := range in {
		sv.ID = strings.TrimSpace(sv.ID)
		addr, err := NormalizeURL(sv.URL)
		if sv.ID == "" || sv.ID == ScopeLocal || seenID[sv.ID] || err != nil || strings.TrimSpace(sv.URL) == "" {
			continue
		}
		sv.URL = addr
		sv.Name = uniqueName(out, "", cleanName(sv.Name), hostName(addr))
		seenID[sv.ID] = true
		out = append(out, sv)
	}
	return out
}

// activeServer finds the saved server the active scope names.
func activeServer(servers []settings.Server, scope string) (settings.Server, bool) {
	for _, sv := range servers {
		if sv.ID == scope {
			return sv, true
		}
	}
	return settings.Server{}, false
}

// hostName is the host of an address, the name a server gets when the user
// enters none.
func hostName(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" {
		return "deploy server"
	}
	return u.Hostname()
}

// cleanName trims a name and keeps it to one printable line of MaxNameLen runes.
func cleanName(name string) string {
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if utf8.RuneCountInString(name) > MaxNameLen {
		name = string([]rune(name)[:MaxNameLen])
	}
	return name
}

// uniqueName returns name, or fallback when it is empty, made different from
// every other server's name (ignoring case) by a numeric suffix. exceptID is the
// server being edited, which does not count against itself.
func uniqueName(servers []settings.Server, exceptID, name, fallback string) string {
	if name == "" {
		name = fallback
	}
	candidate := name
	for n := 2; nameTaken(servers, exceptID, candidate); n++ {
		candidate = fmt.Sprintf("%s %d", name, n)
	}
	return candidate
}

func nameTaken(servers []settings.Server, exceptID, name string) bool {
	if strings.EqualFold(name, LocalName) {
		return true
	}
	for _, sv := range servers {
		if sv.ID != exceptID && strings.EqualFold(sv.Name, name) {
			return true
		}
	}
	return false
}

// checkServer validates what the user typed for a new server (id "") or an edit
// of the server with that id, against the others already saved, and returns the
// server to store. An empty name becomes the address's host name; a name that is
// typed but unusable is an error the user fixes (AddressError).
func checkServer(servers []settings.Server, id, rawName, rawURL string) (settings.Server, error) {
	if strings.TrimSpace(rawURL) == "" {
		return settings.Server{}, &AddressError{"enter the deploy server's web UI address"}
	}
	addr, err := NormalizeURL(rawURL)
	if err != nil {
		return settings.Server{}, err
	}
	name := cleanName(rawName)
	if name == "" {
		name = uniqueName(servers, id, "", hostName(addr))
	} else if nameTaken(servers, id, name) {
		return settings.Server{}, &AddressError{fmt.Sprintf("there is already a deploy server (or scope) named %q: pick another name", name)}
	}
	for _, sv := range servers {
		if sv.ID != id && strings.EqualFold(sv.URL, addr) {
			return settings.Server{}, &AddressError{fmt.Sprintf("that address is already saved as %q", sv.Name)}
		}
	}
	return settings.Server{ID: id, Name: name, URL: addr}, nil
}

// newID makes the stable ID of a new server: random, and not one already used.
func newID(servers []settings.Server) string {
	for {
		var b [4]byte
		_, _ = rand.Read(b[:])
		id := "s" + hex.EncodeToString(b[:])
		if _, taken := activeServer(servers, id); !taken {
			return id
		}
	}
}
