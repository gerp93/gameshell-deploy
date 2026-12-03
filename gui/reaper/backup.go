package reaper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"gameshell-deploy-gui/deployconf"
)

// Backuper takes the backup that must exist before a game's database droplet is
// deleted.
type Backuper interface {
	// Check says, without touching the droplet or the disk, whether a backup of
	// app could be taken now, and where it would go. Report mode uses it.
	Check(app string) (where string, err error)
	// Backup dumps the droplet's database, encrypts it, verifies it and stores
	// it. It returns only after every check passed.
	Backup(ctx context.Context, app string, d Droplet) (BackupResult, error)
}

// BackupResult says where a backup went. Never its contents.
type BackupResult struct {
	Paths []string
	// Bytes is the size of the encrypted file.
	Bytes int64
	// DumpBytes is the size of the database dump inside it.
	DumpBytes int64
}

// Cmd is one subprocess. Passphrase, when set, reaches the process on file
// descriptor 3 (gpg's --passphrase-fd 3), never argv, environment or a file.
type Cmd struct {
	Name       string
	Args       []string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	Passphrase string
}

// Runner runs a Cmd to completion. ExecRunner is the real one; tests use fakes.
type Runner interface {
	Run(ctx context.Context, c Cmd) error
}

// ExecRunner runs real subprocesses.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, c Cmd) error {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, c.Stdout, c.Stderr
	var feed func()
	if c.Passphrase != "" {
		if runtime.GOOS == "windows" {
			return errors.New("passing the passphrase on a file descriptor is not supported on Windows")
		}
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		defer r.Close()
		cmd.ExtraFiles = []*os.File{r} // descriptor 3 in the child
		feed = func() {
			_, _ = io.WriteString(w, c.Passphrase)
			_ = w.Close()
		}
		if err := cmd.Start(); err != nil {
			_ = w.Close()
			return err
		}
		feed()
		return cmd.Wait()
	}
	return cmd.Run()
}

// SSHBackuper dumps a game's MariaDB over ssh and stores it GPG-encrypted, the
// way delete.sh does: `mariadb-dump --order-by-primary DB | sed` strips DEFINER
// clauses, and the dump must pass the same checks (not empty, written just now,
// at least MinDumpBytes, ending in MariaDB's "-- Dump completed on " trailer).
// Differences from delete.sh, all to keep a database off the disk in the clear:
// the dump is streamed straight into gpg instead of through /root/backup.sql and
// scp, nothing decrypted is ever written here, and the encrypted file is
// decrypted again and compared before it is trusted.
type SSHBackuper struct {
	// GamesDir is the folder holding games/<app>/ (paths.GamesDir): the backup is
	// written to GamesDir/<app>/backups/, where create.sh looks for it.
	GamesDir string
	// KeyPath is the ssh identity authorized on the droplets.
	KeyPath string
	// CopyDir, when set, also receives a copy (CopyDir/<app>/<file>), for a
	// folder that an offsite backup covers.
	CopyDir string
	// Passphrase returns GPG_PASSPHRASE. It is only ever handed to gpg on fd 3.
	Passphrase func() string
	Runner     Runner
	Now        func() time.Time
	// Redact lists strings (secrets) to blank out of error text.
	Redact func() []string
	// DBName finds the database name; nil reads DB_NAME from the game's deploy.conf.
	DBName func(app string) (string, error)
}

// MinDumpBytes is delete.sh's "too small" limit.
const MinDumpBytes = 1024

var (
	appNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	dbNamePattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,47}$`)
	trailerPrefix  = []byte("-- Dump completed on ")
)

func (b *SSHBackuper) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *SSHBackuper) backupsDir(app string) string {
	return filepath.Join(b.GamesDir, app, "backups")
}

func (b *SSHBackuper) dbName(app string) (string, error) {
	var name string
	var err error
	if b.DBName != nil {
		name, err = b.DBName(app)
	} else {
		var conf deployconf.DeployConf
		conf, err = deployconf.Load(filepath.Join(b.GamesDir, app, "deploy.conf"))
		name = conf.DBName
	}
	if err != nil {
		return "", fmt.Errorf("cannot read DB_NAME for %s: %w", app, err)
	}
	if !dbNamePattern.MatchString(name) {
		return "", fmt.Errorf("DB_NAME for %s is missing or not a plain database name", app)
	}
	return name, nil
}

// Check is described on Backuper.
func (b *SSHBackuper) Check(app string) (string, error) {
	if !appNamePattern.MatchString(app) {
		return "", fmt.Errorf("unexpected app name %q", app)
	}
	where := filepath.Join(b.backupsDir(app), "<time>_backup_"+app+".sql.gpg")
	if b.CopyDir != "" {
		where += " and a copy in " + filepath.Join(b.CopyDir, app)
	}
	if b.Passphrase == nil || b.Passphrase() == "" {
		return where, errors.New("GPG_PASSPHRASE is not set")
	}
	if _, err := os.Stat(b.KeyPath); err != nil {
		return where, errors.New("the ssh key is not readable")
	}
	if _, err := b.dbName(app); err != nil {
		return where, err
	}
	return where, nil
}

func (b *SSHBackuper) sanitize(s string) string {
	var secrets []string
	if b.Redact != nil {
		secrets = b.Redact()
	}
	if b.Passphrase != nil {
		secrets = append(secrets, b.Passphrase())
	}
	return Sanitize(s, secrets)
}

// Backup is described on Backuper.
func (b *SSHBackuper) Backup(ctx context.Context, app string, d Droplet) (res BackupResult, err error) {
	if _, err := b.Check(app); err != nil {
		return res, err
	}
	db, err := b.dbName(app)
	if err != nil {
		return res, err
	}
	if ip := net.ParseIP(d.PublicIPv4); ip == nil || ip.To4() == nil {
		return res, errors.New("the droplet has no public IPv4 address")
	}
	passphrase := b.Passphrase()
	dir := b.backupsDir(app)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return res, fmt.Errorf("cannot create %s: %w", dir, err)
	}
	stamp := b.now().Format("20060102150405")
	final := filepath.Join(dir, stamp+"_backup_"+app+".sql.gpg")
	partial := filepath.Join(dir, "."+stamp+"_backup_"+app+".sql.gpg.partial")
	defer os.Remove(partial) // a no-op once it has been renamed

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// 1. Dump over ssh, straight into gpg.
	dump := &dumpChecker{}
	pr, pw := io.Pipe()
	var gpgErr, sshErr bytes.Buffer
	var wg sync.WaitGroup
	var gpgRunErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		gpgRunErr = b.Runner.Run(ctx, Cmd{
			Name:  "gpg",
			Args:  []string{"--batch", "--yes", "--pinentry-mode", "loopback", "--passphrase-fd", "3", "-c", "--output", partial, "-"},
			Stdin: pr, Stderr: &limitedBuffer{buf: &gpgErr}, Passphrase: passphrase,
		})
		// If gpg stopped early, unblock the writer.
		_ = pr.CloseWithError(errors.New("gpg stopped"))
	}()
	// The same dump delete.sh takes. pipefail so a failed mariadb-dump is an ssh
	// error and not just a short file (the trailer check below catches it too).
	remote := "set -o pipefail; mariadb-dump --order-by-primary " + db + " | sed -e 's/DEFINER[ ]*=[ ]*[^*]*\\*/\\*/'"
	sshRunErr := b.Runner.Run(ctx, Cmd{
		Name: "ssh",
		Args: []string{
			"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
			"-o", "LogLevel=ERROR", "-o", "IdentitiesOnly=yes", "-o", "ConnectTimeout=20",
			"-i", b.KeyPath, "root@" + d.PublicIPv4, remote,
		},
		Stdout: io.MultiWriter(dump, pw), Stderr: &limitedBuffer{buf: &sshErr},
	})
	_ = pw.Close()
	wg.Wait()
	if sshRunErr != nil {
		return res, fmt.Errorf("the database dump over ssh failed: %s", b.sanitize(firstNonEmpty(sshErr.String(), sshRunErr.Error())))
	}
	if gpgRunErr != nil {
		return res, fmt.Errorf("gpg could not encrypt the dump: %s", b.sanitize(firstNonEmpty(gpgErr.String(), gpgRunErr.Error())))
	}

	// 2. delete.sh's checks, on the dump and on the file.
	if err := dump.check(); err != nil {
		return res, err
	}
	fi, err := os.Stat(partial)
	if err != nil {
		return res, errors.New("backup failed: the encrypted file was not written")
	}
	if fi.Size() == 0 {
		return res, errors.New("backup failed: the encrypted file is empty")
	}
	if age := b.now().Sub(fi.ModTime()); age > time.Minute {
		return res, errors.New("backup failed: the encrypted file is older than 1 minute")
	}

	// 3. It must decrypt, to exactly what was dumped.
	back := &dumpChecker{}
	var decErr bytes.Buffer
	if err := b.Runner.Run(ctx, Cmd{
		Name:   "gpg",
		Args:   []string{"--batch", "--pinentry-mode", "loopback", "--passphrase-fd", "3", "-d", partial},
		Stdout: back, Stderr: &limitedBuffer{buf: &decErr}, Passphrase: passphrase,
	}); err != nil {
		return res, fmt.Errorf("the encrypted backup did not decrypt: %s", b.sanitize(firstNonEmpty(decErr.String(), err.Error())))
	}
	if back.size != dump.size || string(back.tail) != string(dump.tail) {
		return res, errors.New("the encrypted backup decrypts to something different from the dump")
	}

	// 4. Keep it.
	if err := os.Rename(partial, final); err != nil {
		return res, fmt.Errorf("cannot store the backup: %w", err)
	}
	res = BackupResult{Paths: []string{final}, Bytes: fi.Size(), DumpBytes: dump.size}
	if b.CopyDir != "" {
		copyPath, err := b.copyTo(final, app, fi.Size())
		if err != nil {
			return res, fmt.Errorf("the backup is in %s but copying it to %s failed: %w", final, b.CopyDir, err)
		}
		res.Paths = append(res.Paths, copyPath)
	}
	return res, nil
}

// copyTo copies src (already verified) into CopyDir/<app>/ via a temporary name,
// and checks the size.
func (b *SSHBackuper) copyTo(src, app string, size int64) (string, error) {
	dir := filepath.Join(b.CopyDir, app)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, filepath.Base(src))
	tmp := filepath.Join(dir, "."+filepath.Base(src)+".partial")
	defer os.Remove(tmp)
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if n != size {
		return "", errors.New("the copy is not the same size")
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// dumpChecker counts a dump's bytes and keeps its tail for the trailer check,
// without keeping the dump.
type dumpChecker struct {
	size int64
	tail []byte
}

const tailKeep = 4096

func (d *dumpChecker) Write(p []byte) (int, error) {
	d.size += int64(len(p))
	d.tail = append(d.tail, p...)
	if len(d.tail) > tailKeep {
		d.tail = append([]byte(nil), d.tail[len(d.tail)-tailKeep:]...)
	}
	return len(p), nil
}

// check applies delete.sh's content checks.
func (d *dumpChecker) check() error {
	if d.size == 0 {
		return errors.New("backup failed: the dump is empty")
	}
	if d.size < MinDumpBytes {
		return errors.New("backup failed: the dump is too small")
	}
	t := bytes.TrimSuffix(d.tail, []byte("\n"))
	if i := bytes.LastIndexByte(t, '\n'); i >= 0 {
		t = t[i+1:]
	}
	if !bytes.HasPrefix(t, trailerPrefix) {
		return errors.New("backup failed: the dump does not end with MariaDB's completion trailer (cut short?)")
	}
	return nil
}

// limitedBuffer keeps at most 4 KiB of a process's stderr for error messages.
type limitedBuffer struct {
	buf *bytes.Buffer
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := 4096 - l.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.buf.Write(p[:room])
	}
	return len(p), nil
}
