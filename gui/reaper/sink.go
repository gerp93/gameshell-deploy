package reaper

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// Outcomes of one entry.
const (
	OutcomeDeleted     = "deleted"
	OutcomeWouldDelete = "would-delete"
	OutcomeFailed      = "failed"
	// OutcomeSkipped is a resource the pass chose not to touch (with the reason
	// in Error), or a pass that did nothing (no token, cap hit).
	OutcomeSkipped = "skipped"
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
			out = append(out, entries[j])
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
