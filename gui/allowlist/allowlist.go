// Package allowlist says which apps this gameshell-deploy may deploy, redeploy,
// tear down or publish. It reads the same list the bash scripts do (see
// templates/allowlist.sh): $GAMESHELL_DEPLOY_ALLOWED_APPS if the operator set it,
// else templates/allowed-apps in the scripts folder. Names must match exactly;
// a missing or empty list refuses everything. The list comes only from the
// server's environment and files, never from a request.
package allowlist

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Env is the operator's override of the shipped list.
const Env = "GAMESHELL_DEPLOY_ALLOWED_APPS"

// FileRel is the shipped list, relative to the scripts folder (ops dir).
var FileRel = filepath.Join("templates", "allowed-apps")

// namePattern is what a list entry (and so any allowed name) looks like. The
// bash helper uses the same pattern.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// List is a loaded allow list.
type List struct {
	names  []string
	set    map[string]bool
	source string
}

// Load reads the list: lookup(Env) when it is non-empty, else the shipped file
// under opsDir. A file that cannot be read yields an empty List and an error;
// callers keep the (refuse-everything) List so they fail closed.
func Load(opsDir string, lookup func(string) string) (*List, error) {
	if raw := strings.TrimSpace(lookup(Env)); raw != "" {
		return parse(raw, "$"+Env), nil
	}
	path := filepath.Join(opsDir, FileRel)
	data, err := os.ReadFile(path)
	if err != nil {
		return parse("", path), fmt.Errorf("allowed-apps list: %w", err)
	}
	return parse(string(data), path), nil
}

// parse reads names separated by commas, spaces or new lines, dropping "#"
// comments and anything that is not a valid name (so garbage refuses, never
// allows).
func parse(text, source string) *List {
	l := &List{set: map[string]bool{}, source: source}
	for _, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		for _, f := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\r' }) {
			if namePattern.MatchString(f) && !l.set[f] {
				l.set[f] = true
				l.names = append(l.names, f)
			}
		}
	}
	sort.Strings(l.names)
	return l
}

// New builds a List from names, for tests and callers that already hold one.
func New(names ...string) *List { return parse(strings.Join(names, "\n"), "given") }

// Allows reports whether name is exactly one of the allowed names. Case,
// whitespace, path separators and anything else odd never match.
func (l *List) Allows(name string) bool {
	return l != nil && l.set[name]
}

// Names returns the allowed names, sorted.
func (l *List) Names() []string {
	if l == nil {
		return []string{}
	}
	return append([]string{}, l.names...)
}

// Source says where the list came from, for logs.
func (l *List) Source() string {
	if l == nil {
		return ""
	}
	return l.source
}

// ErrNotAllowed is wrapped by Check's error.
var ErrNotAllowed = errors.New("not on the allowed-apps list")

// Check returns nil when name is allowed, else an error that names the list.
func (l *List) Check(name string) error {
	if l.Allows(name) {
		return nil
	}
	return fmt.Errorf("%q is %w (allowed: %s)", name, ErrNotAllowed, strings.Join(l.Names(), ", "))
}
