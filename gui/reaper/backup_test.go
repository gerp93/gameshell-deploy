package reaper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gameshell-deploy-gui/allowlist"
)

const fakePassphrase = "correct-horse-FAKE-passphrase"

func validDump() string {
	return "-- MariaDB dump 10.19\nCREATE TABLE t (id int);\nINSERT INTO t VALUES (1),(2); -- SECRETROW\n" +
		strings.Repeat("-- padding line to get past the minimum size\n", 40) +
		"-- Dump completed on 2026-01-01 12:00:00\n"
}

// fakeRunner stands in for ssh and gpg. "Encryption" is a visible prefix, so
// the tests can tell a plaintext write from an encrypted one.
type fakeRunner struct {
	dump        string
	sshErr      error
	gpgEncErr   error
	gpgDecWrong bool
	gpgDecErr   error
	calls       []Cmd
}

func (f *fakeRunner) Run(ctx context.Context, c Cmd) error {
	f.calls = append(f.calls, Cmd{Name: c.Name, Args: append([]string{}, c.Args...), Passphrase: c.Passphrase})
	switch c.Name {
	case "ssh":
		if f.sshErr != nil {
			io.WriteString(c.Stderr, "ssh: "+f.sshErr.Error())
			return f.sshErr
		}
		io.WriteString(c.Stdout, f.dump)
		return nil
	case "gpg":
		args := strings.Join(c.Args, " ")
		if strings.Contains(args, " -d ") || strings.HasPrefix(args, "-d ") || strings.Contains(args, "-d ") && !strings.Contains(args, " -c ") {
			if f.gpgDecErr != nil {
				io.WriteString(c.Stderr, "gpg: decryption failed: Bad session key")
				return f.gpgDecErr
			}
			data, err := os.ReadFile(c.Args[len(c.Args)-1])
			if err != nil {
				return err
			}
			out := strings.TrimPrefix(string(data), "GPGFAKE:")
			if f.gpgDecWrong {
				out = "something else entirely"
			}
			io.WriteString(c.Stdout, out)
			return nil
		}
		in, _ := io.ReadAll(c.Stdin)
		if f.gpgEncErr != nil {
			io.WriteString(c.Stderr, "gpg: signing failed")
			return f.gpgEncErr
		}
		var outPath string
		for i, a := range c.Args {
			if a == "--output" {
				outPath = c.Args[i+1]
			}
		}
		return os.WriteFile(outPath, append([]byte("GPGFAKE:"), in...), 0o600)
	}
	return fmt.Errorf("unexpected command %s", c.Name)
}

func newBackuper(t *testing.T, run Runner) (*SSHBackuper, string, string) {
	t.Helper()
	games := t.TempDir()
	key := filepath.Join(t.TempDir(), "id_ed25519")
	os.WriteFile(key, []byte("not a real key"), 0o600)
	return &SSHBackuper{
		GamesDir:   games,
		KeyPath:    key,
		Passphrase: func() string { return fakePassphrase },
		Runner:     run,
		Now:        time.Now,
		DBName:     func(string) (string, error) { return "CARD_JUDGE", nil },
	}, games, key
}

var testDroplet = Droplet{ID: "7", Name: "card-judge-database", PublicIPv4: "203.0.113.9"}

func TestSSHBackupSuccess(t *testing.T) {
	run := &fakeRunner{dump: validDump()}
	b, games, key := newBackuper(t, run)
	copyDir := t.TempDir()
	b.CopyDir = copyDir

	res, err := b.Backup(context.Background(), "card-judge", testDroplet)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Paths) != 2 || res.DumpBytes != int64(len(validDump())) || res.Bytes <= res.DumpBytes {
		t.Fatalf("result = %+v", res)
	}
	primary := res.Paths[0]
	if filepath.Dir(primary) != filepath.Join(games, "card-judge", "backups") || !strings.HasSuffix(primary, "_backup_card-judge.sql.gpg") {
		t.Errorf("primary = %s", primary)
	}
	if filepath.Dir(res.Paths[1]) != filepath.Join(copyDir, "card-judge") {
		t.Errorf("copy = %s", res.Paths[1])
	}
	a, _ := os.ReadFile(primary)
	c, _ := os.ReadFile(res.Paths[1])
	if !bytes.Equal(a, c) || !bytes.HasPrefix(a, []byte("GPGFAKE:")) {
		t.Error("the stored file should be the encrypted one, and the copy identical")
	}
	// No plaintext and no partial files anywhere.
	for _, dir := range []string{filepath.Dir(primary), filepath.Dir(res.Paths[1])} {
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Errorf("%s holds %d files, want 1", dir, len(entries))
		}
	}
	// ssh: the key, the droplet, delete.sh's dump command; gpg: passphrase on
	// fd 3, never on the command line.
	var sawSSH, sawEnc bool
	for _, c := range run.calls {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, fakePassphrase) {
			t.Errorf("passphrase in argv: %s %s", c.Name, joined)
		}
		if c.Name == "ssh" {
			sawSSH = true
			for _, want := range []string{"BatchMode=yes", "-i " + key, "root@203.0.113.9", "mariadb-dump --order-by-primary CARD_JUDGE", "DEFINER"} {
				if !strings.Contains(joined, want) {
					t.Errorf("ssh args lack %q: %s", want, joined)
				}
			}
		}
		if c.Name == "gpg" && strings.Contains(joined, "-c ") {
			sawEnc = true
			if c.Passphrase != fakePassphrase || !strings.Contains(joined, "--passphrase-fd 3") {
				t.Errorf("gpg not given the passphrase on fd 3: %+v", c)
			}
		}
	}
	if !sawSSH || !sawEnc {
		t.Errorf("calls = %+v", run.calls)
	}
}

func TestSSHBackupFailureModes(t *testing.T) {
	short := "-- Dump completed on 2026-01-01 12:00:00\n"
	cases := []struct {
		name   string
		setup  func(r *fakeRunner, b *SSHBackuper)
		wantIn string
	}{
		{"no passphrase", func(r *fakeRunner, b *SSHBackuper) { b.Passphrase = func() string { return "" } }, "GPG_PASSPHRASE is not set"},
		{"no ssh key", func(r *fakeRunner, b *SSHBackuper) { b.KeyPath = filepath.Join(t.TempDir(), "missing") }, "ssh key is not readable"},
		{"bad db name", func(r *fakeRunner, b *SSHBackuper) {
			b.DBName = func(string) (string, error) { return "x; rm -rf /", nil }
		}, "DB_NAME"},
		{"db name unreadable", func(r *fakeRunner, b *SSHBackuper) {
			b.DBName = func(string) (string, error) { return "", errors.New("no deploy.conf") }
		}, "DB_NAME"},
		{"no public ip", func(r *fakeRunner, b *SSHBackuper) {}, "no public IPv4"},
		{"ssh fails", func(r *fakeRunner, b *SSHBackuper) { r.sshErr = errors.New("exit status 255") }, "dump over ssh failed"},
		{"gpg fails", func(r *fakeRunner, b *SSHBackuper) { r.gpgEncErr = errors.New("exit status 2") }, "gpg could not encrypt"},
		{"empty dump", func(r *fakeRunner, b *SSHBackuper) { r.dump = "" }, "dump is empty"},
		{"too small", func(r *fakeRunner, b *SSHBackuper) { r.dump = short }, "too small"},
		{"no trailer (cut short)", func(r *fakeRunner, b *SSHBackuper) {
			r.dump = strings.TrimSuffix(validDump(), "-- Dump completed on 2026-01-01 12:00:00\n")
		}, "completion trailer"},
		{"does not decrypt", func(r *fakeRunner, b *SSHBackuper) { r.gpgDecErr = errors.New("exit status 2") }, "did not decrypt"},
		{"decrypts to something else", func(r *fakeRunner, b *SSHBackuper) { r.gpgDecWrong = true }, "something different"},
		{"stale file", func(r *fakeRunner, b *SSHBackuper) {
			real := time.Now
			b.Now = func() time.Time { return real().Add(2 * time.Minute) }
		}, "older than 1 minute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := &fakeRunner{dump: validDump()}
			b, games, _ := newBackuper(t, run)
			d := testDroplet
			if tc.name == "no public ip" {
				d.PublicIPv4 = ""
			}
			tc.setup(run, b)
			res, err := b.Backup(context.Background(), "card-judge", d)
			if err == nil {
				t.Fatalf("expected a failure, got %+v", res)
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("error = %q, want it to mention %q", err, tc.wantIn)
			}
			// Nothing is kept, and nothing leaks.
			if matches, _ := filepath.Glob(filepath.Join(games, "card-judge", "backups", "*")); len(matches) != 0 {
				t.Errorf("left files behind: %v", matches)
			}
			if hidden, _ := filepath.Glob(filepath.Join(games, "card-judge", "backups", ".*")); len(hidden) != 0 {
				t.Errorf("left partial files behind: %v", hidden)
			}
			for _, secret := range []string{fakePassphrase, "SECRETROW"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks %q: %v", secret, err)
				}
			}
		})
	}
}

func TestSSHBackupCopyFailureKeepsPrimary(t *testing.T) {
	run := &fakeRunner{dump: validDump()}
	b, games, _ := newBackuper(t, run)
	blocker := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocker, []byte("x"), 0o600)
	b.CopyDir = filepath.Join(blocker, "sub") // a path under a regular file cannot be created
	res, err := b.Backup(context.Background(), "card-judge", testDroplet)
	if err == nil || !strings.Contains(err.Error(), "copying it") {
		t.Fatalf("err = %v", err)
	}
	if len(res.Paths) != 1 {
		t.Errorf("result = %+v", res)
	}
	if matches, _ := filepath.Glob(filepath.Join(games, "card-judge", "backups", "*.sql.gpg")); len(matches) != 1 {
		t.Errorf("the primary backup should be kept: %v", matches)
	}
}

func TestSSHBackupCheck(t *testing.T) {
	b, games, _ := newBackuper(t, &fakeRunner{})
	where, err := b.Check("card-judge")
	if err != nil || !strings.Contains(where, filepath.Join(games, "card-judge", "backups")) {
		t.Errorf("Check = %q %v", where, err)
	}
	if _, err := b.Check("../x"); err == nil {
		t.Error("odd app name accepted")
	}
	// Check touches nothing.
	if entries, _ := os.ReadDir(games); len(entries) != 0 {
		t.Errorf("Check created %v", entries)
	}
}

// With a real gpg, the same pipeline must round-trip: ssh is faked, gpg is not.
func TestSSHBackupWithRealGPG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("passphrase-on-fd-3 needs Unix")
	}
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("no gpg")
	}
	fake := &fakeRunner{dump: validDump()}
	b, _, _ := newBackuper(t, nil)
	b.Runner = runnerFunc(func(ctx context.Context, c Cmd) error {
		if c.Name == "ssh" {
			return fake.Run(ctx, c)
		}
		return ExecRunner{}.Run(ctx, c)
	})
	t.Setenv("GNUPGHOME", t.TempDir())
	res, err := b.Backup(context.Background(), "card-judge", testDroplet)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := os.ReadFile(res.Paths[0])
	if bytes.Contains(enc, []byte("SECRETROW")) || bytes.Contains(enc, []byte("CREATE TABLE")) {
		t.Error("the stored file is not encrypted")
	}
	// Decrypt it independently.
	cmd := exec.Command("gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", fakePassphrase, "-d", res.Paths[0])
	out, err := cmd.Output()
	if err != nil || string(out) != validDump() {
		t.Errorf("round trip failed: %v", err)
	}
	// A wrong passphrase must not decrypt.
	bad := exec.Command("gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "wrong", "-d", res.Paths[0])
	if err := bad.Run(); err == nil {
		t.Error("decrypted with the wrong passphrase")
	}
}

type runnerFunc func(ctx context.Context, c Cmd) error

func (f runnerFunc) Run(ctx context.Context, c Cmd) error { return f(ctx, c) }

// --- naming and the pass --------------------------------------------------

func TestAppOf(t *testing.T) {
	l := allowlist.New("card-judge", "timeline-trivia", "track-timeline")
	for name, want := range map[string]string{
		"card-judge-database":     "card-judge",
		"track-timeline-database": "track-timeline",
		"card-judge":              UnknownApp,
		"card-judge-database-2":   UnknownApp,
		"evil-database":           UnknownApp,
		"Card-Judge-database":     UnknownApp,
		"x-card-judge-database":   UnknownApp,
		"-database":               UnknownApp,
		"":                        UnknownApp,
	} {
		if got := AppOf(name, l); got != want {
			t.Errorf("AppOf(%q) = %q, want %q", name, got, want)
		}
	}
	if AppOf("card-judge-database", nil) != UnknownApp {
		t.Error("no list: everything is unknown")
	}
}

type fakeBackuper struct {
	calls    []string
	err      error
	checkErr error
	order    *[]string
	cloud    *fakeCloud
}

func (f *fakeBackuper) Check(app string) (string, error) {
	return "/state/games/" + app + "/backups/<time>_backup_" + app + ".sql.gpg", f.checkErr
}

func (f *fakeBackuper) Backup(ctx context.Context, app string, d Droplet) (BackupResult, error) {
	f.calls = append(f.calls, app+"@"+d.PublicIPv4)
	if f.cloud != nil {
		f.cloud.mu.Lock()
		f.cloud.record("backup " + app)
		f.cloud.mu.Unlock()
	}
	if f.err != nil {
		return BackupResult{}, f.err
	}
	return BackupResult{Paths: []string{"/state/games/" + app + "/backups/20260101120000_backup_" + app + ".sql.gpg"}, Bytes: 900, DumpBytes: 2400}, nil
}

// twoApps: a known app's database droplet (with a volume and an IP), an unknown
// droplet, and a young one.
func twoApps() *fakeCloud {
	f := newFake()
	f.droplets = []Droplet{
		{ID: "1", Name: "card-judge-database", Region: "nyc3", CreatedAt: ago(5 * time.Hour), PublicIPv4: "203.0.113.1"},
		{ID: "2", Name: "mystery", Region: "nyc3", CreatedAt: ago(6 * time.Hour), PublicIPv4: "203.0.113.2"},
		{ID: "3", Name: "track-timeline-database", Region: "nyc3", CreatedAt: ago(10 * time.Minute)},
	}
	f.volumes = []Volume{{ID: "v1", Name: "vol", DropletIDs: []string{"1"}}}
	f.ips = []ReservedIP{{IP: "1.1.1.1", DropletID: "1"}}
	return f
}

func appHarness(t *testing.T, mode Mode, f *fakeCloud, b Backuper) *harness {
	h := newHarness(t, mode, f)
	h.r.opts.Allowed = allowlist.New("card-judge", "timeline-trivia", "track-timeline")
	h.r.opts.Backup = b
	return h
}

func entryFor(p *PassResult, typ, id string) (Entry, bool) {
	for _, e := range p.Entries {
		if e.Type == typ && e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

func TestReportShowsAppAndBackupPlanWithoutTouchingAnything(t *testing.T) {
	f := twoApps()
	b := &fakeBackuper{}
	h := appHarness(t, ModeReport, f, b)
	p := h.pass(t)
	if len(b.calls) != 0 || len(f.deletes()) != 0 {
		t.Fatalf("report mode touched things: backups %v deletes %v", b.calls, f.deletes())
	}
	known, _ := entryFor(p, TypeDroplet, "1")
	if known.App != "card-judge" || known.Outcome != OutcomeWouldDelete || !strings.Contains(known.Note, "backup would be taken first, to /state/games/card-judge/backups/") {
		t.Errorf("known droplet = %+v", known)
	}
	vol, _ := entryFor(p, TypeVolume, "v1")
	ip, _ := entryFor(p, TypeReservedIP, "1.1.1.1")
	if vol.App != "card-judge" || ip.App != "card-judge" {
		t.Errorf("children should carry the app: %+v %+v", vol, ip)
	}
	unknown, _ := entryFor(p, TypeDroplet, "2")
	if unknown.App != UnknownApp || unknown.Outcome != OutcomeWouldDelete || unknown.Note != "no backup: unknown app" {
		t.Errorf("unknown droplet = %+v", unknown)
	}
	if _, ok := entryFor(p, TypeDroplet, "3"); ok {
		t.Error("the young droplet must not be listed")
	}

	// A backup that could not be taken is said up front.
	b.checkErr = errors.New("GPG_PASSPHRASE is not set")
	known, _ = entryFor(h.pass(t), TypeDroplet, "1")
	if !strings.Contains(known.Note, "backup would FAIL (GPG_PASSPHRASE is not set)") {
		t.Errorf("note = %q", known.Note)
	}
	h2 := appHarness(t, ModeReport, twoApps(), nil)
	known, _ = entryFor(h2.pass(t), TypeDroplet, "1")
	if !strings.Contains(known.Note, "no backup is configured") {
		t.Errorf("note = %q", known.Note)
	}
}

func TestBackupTakenBeforeDeletion(t *testing.T) {
	f := twoApps()
	b := &fakeBackuper{cloud: f}
	h := appHarness(t, ModeDelete, f, b)
	p := h.pass(t)

	if len(b.calls) != 1 || b.calls[0] != "card-judge@203.0.113.1" {
		t.Errorf("backups = %v (only the known app's database, using its address)", b.calls)
	}
	var backupAt, deleteAt = -1, -1
	for i, c := range f.calls {
		if c == "backup card-judge" {
			backupAt = i
		}
		if c == "delete droplet 1" {
			deleteAt = i
		}
	}
	if backupAt < 0 || deleteAt < 0 || backupAt > deleteAt {
		t.Errorf("backup at %d, delete at %d: the backup must come first", backupAt, deleteAt)
	}
	bk, ok := entryFor(p, TypeBackup, "1")
	if !ok || bk.Outcome != OutcomeBackedUp || !strings.Contains(bk.Note, "/state/games/card-judge/backups/") || !strings.Contains(bk.Note, "900 bytes") {
		t.Errorf("backup entry = %+v", bk)
	}
	for _, id := range []string{"1", "2"} {
		if e, _ := entryFor(p, TypeDroplet, id); e.Outcome != OutcomeDeleted {
			t.Errorf("droplet %s = %+v", id, e)
		}
	}
	// The unknown droplet had no database to back up.
	for _, c := range f.calls {
		if c == "backup mystery" {
			t.Error("a backup was taken for an unknown droplet")
		}
	}
	if v, _ := entryFor(p, TypeVolume, "v1"); v.Outcome != OutcomeDeleted {
		t.Errorf("volume = %+v", v)
	}
}

func TestBackupFailureSkipsDropletAndChildrenAndRetries(t *testing.T) {
	f := twoApps()
	b := &fakeBackuper{err: errors.New("the database dump over ssh failed: connection refused")}
	h := appHarness(t, ModeDelete, f, b)
	p := h.pass(t)

	for _, c := range f.deletes() {
		if c != "delete droplet 2" {
			t.Errorf("deleted %q although the backup failed", c)
		}
	}
	e, _ := entryFor(p, TypeDroplet, "1")
	if e.Outcome != OutcomeBackupFailed || !strings.Contains(e.Error, "connection refused") || !strings.HasPrefix(e.Error, "NOT DELETED") {
		t.Errorf("entry = %+v", e)
	}
	if v, _ := entryFor(p, TypeVolume, "v1"); v.Outcome != OutcomeSkipped {
		t.Errorf("volume = %+v", v)
	}
	if ip, _ := entryFor(p, TypeReservedIP, "1.1.1.1"); ip.Outcome != OutcomeSkipped {
		t.Errorf("ip = %+v", ip)
	}
	// The unknown droplet is still reaped, and the failure is flagged.
	if u, _ := entryFor(p, TypeDroplet, "2"); u.Outcome != OutcomeDeleted {
		t.Errorf("unknown droplet = %+v", u)
	}
	st := h.r.Status()
	if st.BackupFailures != 1 {
		t.Errorf("BackupFailures = %d", st.BackupFailures)
	}
	if !strings.Contains(h.logBuf.String(), "WARNING: backup of card-judge-database") {
		t.Errorf("failure not logged loudly:\n%s", h.logBuf.String())
	}

	// Later passes keep trying; once the backup works, it is deleted.
	b.err = nil
	h.pass(t)
	if got := f.deletes(); got[len(got)-3] != "delete droplet 1" {
		t.Errorf("retry did not delete: %v", got)
	}
	if len(b.calls) != 2 {
		t.Errorf("backup attempts = %d, want 2", len(b.calls))
	}
}

func TestNoBackupConfiguredNeverDeletesKnownDatabase(t *testing.T) {
	f := twoApps()
	h := appHarness(t, ModeDelete, f, nil)
	p := h.pass(t)
	if e, _ := entryFor(p, TypeDroplet, "1"); e.Outcome != OutcomeBackupFailed {
		t.Errorf("entry = %+v", e)
	}
	for _, c := range f.deletes() {
		if c == "delete droplet 1" {
			t.Error("deleted a database droplet with no backup configured")
		}
	}
}

func TestBackupFailureOfOneDoesNotStopTheOthers(t *testing.T) {
	f := newFake()
	f.droplets = []Droplet{
		{ID: "1", Name: "card-judge-database", CreatedAt: ago(5 * time.Hour), PublicIPv4: "203.0.113.1"},
		{ID: "2", Name: "timeline-trivia-database", CreatedAt: ago(5 * time.Hour), PublicIPv4: "203.0.113.2"},
	}
	b := &selectiveBackuper{failApp: "card-judge"}
	h := appHarness(t, ModeDelete, f, b)
	p := h.pass(t)
	if e, _ := entryFor(p, TypeDroplet, "1"); e.Outcome != OutcomeBackupFailed {
		t.Errorf("droplet 1 = %+v", e)
	}
	if e, _ := entryFor(p, TypeDroplet, "2"); e.Outcome != OutcomeDeleted {
		t.Errorf("droplet 2 = %+v", e)
	}
}

type selectiveBackuper struct{ failApp string }

func (s *selectiveBackuper) Check(app string) (string, error) { return "/x", nil }
func (s *selectiveBackuper) Backup(ctx context.Context, app string, d Droplet) (BackupResult, error) {
	if app == s.failApp {
		return BackupResult{}, errors.New("boom")
	}
	return BackupResult{Paths: []string{"/x/" + app}, Bytes: 1, DumpBytes: 1}, nil
}

func TestBackupErrorTextNeverHasSecrets(t *testing.T) {
	f := twoApps()
	b := &fakeBackuper{err: fmt.Errorf("gpg said %s and token %s", fakePassphrase, fakeToken)}
	h := appHarness(t, ModeDelete, f, b)
	h.r.opts.LookupEnv = func(k string) string {
		if k == EnvToken {
			return fakeToken
		}
		return ""
	}
	h.pass(t)
	file, _ := os.ReadFile(filepath.Join(h.dir, FileName))
	if strings.Contains(string(file), fakeToken) || strings.Contains(h.logBuf.String(), fakeToken) {
		t.Error("the token leaked")
	}
}

func TestRefusalEntries(t *testing.T) {
	dir := t.TempDir()
	buf := &bytes.Buffer{}
	s := &Sink{Dir: dir, Logger: logNew(buf)}
	s.Refusal(testNow, "RunCreate", "evil\n\"app\x00"+strings.Repeat("x", 500), "someone@github", "not on the allowed-apps list")
	s.Write(Entry{Time: testNow.Format(time.RFC3339), Type: TypeDroplet, ID: "1", Outcome: OutcomeWouldDelete})

	refusals := s.RecentWhere(10, IsRefusal)
	if len(refusals) != 1 {
		t.Fatalf("refusals = %+v", refusals)
	}
	r := refusals[0]
	if r.Type != TypeRefusal || r.Outcome != OutcomeRefused || r.ID != "RunCreate" || r.Login != "someone@github" {
		t.Errorf("refusal = %+v", r)
	}
	if strings.ContainsAny(r.Name, "\n\x00") || len([]rune(r.Name)) > maxRefusedName+1 {
		t.Errorf("name not made safe: %q", r.Name)
	}
	if !strings.Contains(buf.String(), `"type":"refusal"`) {
		t.Errorf("not in the process log:\n%s", buf.String())
	}
	if n := len(s.RecentWhere(10, func(e Entry) bool { return !IsRefusal(e) })); n != 1 {
		t.Errorf("non-refusal entries = %d", n)
	}
}
