package reaper

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Outcomes of one entry.
const (
	OutcomeDeleted     = "deleted"
	OutcomeWouldDelete = "would-delete"
	OutcomeFailed      = "failed"
	// OutcomeSkipped is a resource the pass chose not to touch (with the reason
	// in Error), or a pass that did nothing (no token, cap hit).
	OutcomeSkipped = "skipped"
	// OutcomeBackedUp is a database backup taken before its droplet was deleted.
	OutcomeBackedUp = "backed-up"
	// OutcomeBackupFailed is a droplet that was not deleted because its backup
	// could not be taken. It is retried on every later pass.
	OutcomeBackupFailed = "backup-failed"
	// OutcomeRefused is a request the allowed-apps list turned away.
	OutcomeRefused = "refused"
)

// Entry is one line of the reaper's log: one resource, or (Type "pass") one
// pass-level event. Every field is safe to show: errors are sanitized before an
// Entry is built.
type Entry struct {
	Time    string `json:"time"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	ID      string `json:"id"`
	Age     string `json:"age"`
	Region  string `json:"region"`
	Outcome string `json:"outcome"`
	Error   string `json:"error,omitempty"`
	// Droplet is the reaped droplet a volume or reserved IP belonged to.
	Droplet string `json:"droplet,omitempty"`
	// App is the allowed app a droplet (and its volumes and IPs) belongs to, or
	// "unknown" for one that is not from an allowed app.
	App string `json:"app,omitempty"`
	// Note is extra information that is not an error: where a backup went, or
	// that none is taken.
	Note string `json:"note,omitempty"`
	// Login is who asked, for a refusal that came through the web server.
	Login string `json:"login,omitempty"`
}

// FileName is the log's name inside the state directory.
const FileName = "reaper.log"

// DefaultMaxLogBytes is the size at which the log rotates.
const DefaultMaxLogBytes = 1 << 20

// keptRotations is how many rotated files are kept (reaper.log.1 ... .N).
const keptRotations = 2

// Sink writes entries as JSON lines to the process log and to an append-only
// file with size-based rotation. Either may be absent.
type Sink struct {
	// Dir is where reaper.log lives; empty means no file.
	Dir string
	// Logger receives each line too; nil means no process log.
	Logger *log.Logger
	// MaxBytes is the rotation size; zero means DefaultMaxLogBytes.
	MaxBytes int64

	mu sync.Mutex
}

// Write records e. A failure to write the file is reported to the process log
// and otherwise ignored: a full disk must not stop a pass half way.
func (s *Sink) Write(e Entry) {
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Logger != nil {
		s.Logger.Printf("reaper: %s", line)
	}
	if s.Dir == "" {
		return
	}
	if err := s.appendLine(append(line, '\n')); err != nil && s.Logger != nil {
		s.Logger.Printf("reaper: could not write %s: %v", filepath.Join(s.Dir, FileName), err)
	}
}

func (s *Sink) appendLine(line []byte) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(s.Dir, FileName)
	max := s.MaxBytes
	if max <= 0 {
		max = DefaultMaxLogBytes
	}
	if fi, err := os.Stat(p); err == nil && fi.Size()+int64(len(line)) > max && fi.Size() > 0 {
		s.rotate(p)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// rotate shifts reaper.log -> .1 -> .2, dropping the oldest.
func (s *Sink) rotate(p string) {
	_ = os.Remove(rotated(p, keptRotations))
	for i := keptRotations - 1; i >= 1; i-- {
		_ = os.Rename(rotated(p, i), rotated(p, i+1))
	}
	_ = os.Rename(p, rotated(p, 1))
}

func rotated(p string, n int) string {
	return p + "." + string(rune('0'+n))
}

// Recent returns up to n of the newest entries, newest first. Lines that are
// not valid entries are ignored.
func (s *Sink) Recent(n int) []Entry {
	return s.RecentWhere(n, func(Entry) bool { return true })
}

// RecentWhere is Recent restricted to the entries keep accepts.
func (s *Sink) RecentWhere(n int, keep func(Entry) bool) []Entry {
	if s.Dir == "" || n <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := filepath.Join(s.Dir, FileName)
	var out []Entry
	for i := 0; i <= keptRotations && len(out) < n; i++ {
		path := p
		if i > 0 {
			path = rotated(p, i)
		}
		entries := readEntries(path)
		for j := len(entries) - 1; j >= 0 && len(out) < n; j-- {
			if keep(entries[j]) {
				out = append(out, entries[j])
			}
		}
	}
	return out
}

func readEntries(path string) []Entry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var entries []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Time != "" {
			entries = append(entries, e)
		}
	}
	return entries
}

// Resource type of a refusal entry, and of a backup entry.
const (
	TypeRefusal = "refusal"
	TypeBackup  = "backup"
)

// maxRefusedName bounds the requested name kept in a refusal: it comes from a
// request, so it is untrusted text.
const maxRefusedName = 80

// Refusal records that a request for app was turned away by the allowed-apps
// list: when, which entry point, the requested name (made printable and
// bounded), and the login that asked (empty off the web server). It writes the
// same JSON line and file as the reaper's own entries. reason says why (not on
// the list, or not even a plausible name). Never a request body.
func (s *Sink) Refusal(now time.Time, entryPoint, app, login, reason string) {
	s.Write(Entry{
		Time:    now.UTC().Format(time.RFC3339),
		Type:    TypeRefusal,
		Name:    printable(app, maxRefusedName),
		ID:      printable(entryPoint, 60),
		Outcome: OutcomeRefused,
		Error:   printable(reason, 120),
		Login:   printable(login, 120),
	})
}

// printable replaces anything that is not a printable character with "?" and
// cuts the text to max runes.
func printable(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("…")
			break
		}
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// IsRefusal reports whether e is a refusal entry.
func IsRefusal(e Entry) bool { return e.Type == TypeRefusal }
