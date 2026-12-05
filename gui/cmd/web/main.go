// Command web is the headless front end for gameshell-deploy: the same
// frontend and the same backend as the desktop app, served over HTTP so it can
// run on a server with no display (and no Wails, GTK or webkit — it builds with
// plain `go build`, CGO off). See package web for the protocol and
// the README's "Web mode" section for how it is meant to be deployed: behind
// `tailscale serve`, with secrets in its environment.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gameshell-deploy-gui/allowlist"
	"gameshell-deploy-gui/backend"
	"gameshell-deploy-gui/connection"
	"gameshell-deploy-gui/frontend"
	"gameshell-deploy-gui/paths"
	"gameshell-deploy-gui/reaper"
	"gameshell-deploy-gui/settings"
	"gameshell-deploy-gui/web"
)

// version is stamped at release time by `-X main.version=vX.Y.Z`.
var version = "0.0.0-dev"

const (
	defaultListen = "127.0.0.1:8101"

	envListen      = "GAMESHELL_DEPLOY_LISTEN"
	envLogins      = "GAMESHELL_DEPLOY_ALLOWED_LOGINS"
	envNonLoopback = "GAMESHELL_DEPLOY_ALLOW_NON_LOOPBACK"
	envOpsDir      = "GAMESHELL_DEPLOY_OPS_DIR"
	envHome        = "GAMESHELL_DEPLOY_HOME"
	envDesktopApp  = "GAMESHELL_DEPLOY_ALLOW_DESKTOP_APP"
	// envSecretsSource is free text saying where the server's secrets come from
	// ("Infisical vault: project gameshell, environment prod, path /"); the UI
	// shows it so you know where to edit a secret. Not a secret itself.
	envSecretsSource = "GAMESHELL_DEPLOY_SECRETS_SOURCE"
	// envSecretsPath is the prefix of each secret's place in that store
	// ("gameshell/prod"); the UI shows it as <prefix>/<NAME> beside every secret.
	envSecretsPath = "GAMESHELL_DEPLOY_SECRETS_PATH"
)

// errReload is what run returns after a "Reload secrets" request. It is an
// error on purpose: the process must exit non-zero for a supervisor with
// Restart=on-failure (the Holocron's systemd unit) to start it again, and the
// restart is what reads the secrets afresh.
var errReload = errors.New("reloading: exiting so the service manager restarts it and reads the secrets again")

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gameshell-deploy-web:", err)
		os.Exit(1)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func run(args []string) error {
	fs := flag.NewFlagSet("gameshell-deploy-web", flag.ContinueOnError)
	listen := fs.String("listen", envOr(envListen, defaultListen), "address to listen on ($"+envListen+"); loopback only unless -allow-non-loopback")
	logins := fs.String("allowed-logins", os.Getenv(envLogins), "comma-separated Tailscale logins allowed in, matched against the Tailscale-User-Login header that `tailscale serve` sets ($"+envLogins+") — required")
	nonLoopback := fs.Bool("allow-non-loopback", os.Getenv(envNonLoopback) == "1", "permit listening on a non-loopback address ($"+envNonLoopback+"=1). Anyone who can reach that address can forge the login header, so only do this on a network that is itself trusted")
	opsDir := fs.String("ops-dir", os.Getenv(envOpsDir), "folder holding create.sh, delete.sh, templates/ and deploy.conf.template ($"+envOpsDir+"); default: found above this executable")
	home := fs.String("home", os.Getenv(envHome), "data folder for games/ and settings.json ($"+envHome+"); default: games/ inside -ops-dir, settings in the user config dir")
	desktopApp := fs.Bool("allow-desktop-app", os.Getenv(envDesktopApp) == "1", "let the gameshell-deploy desktop app show this web UI inside its window, under its own scope bar ($"+envDesktopApp+"=1). It adds the app's origins to frame-ancestors; every other page is still refused, and the Tailscale login check is unchanged")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	allowed := splitLogins(*logins)
	if len(allowed) == 0 {
		return fmt.Errorf("no allowed logins: set -allowed-logins or $%s (comma-separated Tailscale logins, e.g. you@example.com)", envLogins)
	}
	if !isLoopback(*listen) && !*nonLoopback {
		return fmt.Errorf("refusing to listen on %q: it is not a loopback address. Bind 127.0.0.1 and put `tailscale serve` in front, or pass -allow-non-loopback if you really mean it", *listen)
	}

	ops := *opsDir
	if ops == "" {
		found, err := backend.FindOpsDir("")
		if err != nil {
			return fmt.Errorf("%w (set -ops-dir / $%s)", err, envOpsDir)
		}
		ops = found
	} else if err := backend.ValidateOpsDir(ops); err != nil {
		return err
	}
	ops, err := filepath.Abs(ops)
	if err != nil {
		return err
	}

	if *home != "" {
		dataDir, err := filepath.Abs(*home)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dataDir, "games"), 0o755); err != nil {
			return fmt.Errorf("data folder: %w", err)
		}
		if err := paths.SetGamesDir(filepath.Join(dataDir, "games")); err != nil {
			return err
		}
		settings.SetDir(dataDir)
	}

	assets, err := frontend.Dist()
	if err != nil {
		return err
	}
	hub := web.NewHub()
	reload := make(chan struct{}, 1)
	logger := log.New(os.Stderr, "", log.LstdFlags)
	// Which apps may be deployed: read once here, from the server's environment
	// and the scripts folder, never from a request. A list that cannot be read
	// refuses everything.
	appList, err := allowlist.Load(ops, os.Getenv)
	if err != nil {
		logger.Printf("WARNING: %v: every app will be refused", err)
	}
	logger.Printf("allowed apps (%s): %s", appList.Source(), strings.Join(appList.Names(), ", "))
	sink := newSink(logger)
	rp := newReaper(logger, sink, appList, ops)
	app := backend.New(backend.Options{
		Version:       version,
		Emit:          hub.Publish,
		Web:           true,
		OpsDir:        ops,
		SecretsSource: os.Getenv(envSecretsSource),
		SecretsPath:   os.Getenv(envSecretsPath),
		Reaper:        rp,
		Allowed:       appList,
		Audit:         sink,
		Reload: func() {
			select {
			case reload <- struct{}{}:
			default:
			}
		},
	})
	var frameAncestors []string
	if *desktopApp {
		frameAncestors = connection.ShellOrigins
		logger.Printf("the desktop app may show this UI in a frame (%s)", strings.Join(frameAncestors, ", "))
	}
	srv, err := web.New(web.Config{API: app, Hub: hub, Assets: assets, AllowedLogins: allowed, FrameAncestors: frameAncestors, Logger: logger})
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	logger.Printf("gameshell-deploy-web %s listening on http://%s (scripts: %s, games: %s)", version, ln.Addr(), ops, paths.GamesDir(ops))
	logger.Printf("allowed logins: %s", strings.Join(allowed, ", "))
	if !isLoopback(*listen) {
		logger.Printf("WARNING: listening on a non-loopback address; the login header can be forged by anything that reaches it")
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	errc := make(chan error, 1)
	go func() { errc <- httpSrv.Serve(ln) }()
	reaperCtx, stopReaper := context.WithCancel(context.Background())
	defer stopReaper()
	go rp.Start(reaperCtx)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-stop:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(ctx)
	case <-reload:
		logger.Printf("reload requested: exiting to read the secrets again")
		// Open event streams would hold a graceful shutdown up, so give it only a
		// moment; nothing is running (ReloadSecrets drained the runner first).
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		return errReload
	}
}

// newSink is the append-only log the reaper and the refusals of the allowed-apps
// list share: the process log, plus reaper.log in the state folder.
func newSink(logger *log.Logger) *reaper.Sink {
	sink := &reaper.Sink{Logger: logger}
	if dir, err := settings.Dir(); err != nil {
		logger.Printf("reaper: no state folder, its log will not be kept in a file: %v", err)
	} else {
		sink.Dir = dir
	}
	return sink
}

// Where the reaper's database backups are made from and copied to.
const (
	envReaperSSHKey  = "GAMESHELL_DEPLOY_REAPER_SSH_KEY"
	envReaperCopyDir = "GAMESHELL_DEPLOY_REAPER_BACKUP_COPY_DIR"
	envGPGPassphrase = "GPG_PASSPHRASE"
)

// newReaper builds the DigitalOcean reaper from the environment. It only exists
// here, in the headless server: the desktop app never constructs one. The mode
// defaults to report (list what it would delete, delete nothing); see package
// reaper for the settings and for what it can destroy.
func newReaper(logger *log.Logger, sink *reaper.Sink, allowed *allowlist.List, ops string) *reaper.Reaper {
	cfg, warnings := reaper.ConfigFromEnv(os.Getenv)
	redact := func() []string {
		return []string{os.Getenv(reaper.EnvToken), os.Getenv(envGPGPassphrase)}
	}
	keyPath := os.Getenv(envReaperSSHKey)
	if keyPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			keyPath = filepath.Join(home, ".ssh", "id_ed25519")
		}
	}
	return reaper.New(reaper.Options{
		Config:    cfg,
		Cloud:     &reaper.Doctl{Redact: redact},
		Sink:      sink,
		Logger:    logger,
		LookupEnv: os.Getenv,
		Warnings:  warnings,
		Allowed:   allowed,
		Backup: &reaper.SSHBackuper{
			GamesDir:   paths.GamesDir(ops),
			KeyPath:    keyPath,
			CopyDir:    os.Getenv(envReaperCopyDir),
			Passphrase: func() string { return os.Getenv(envGPGPassphrase) },
			Runner:     reaper.ExecRunner{},
			Redact:     redact,
		},
	})
}

func splitLogins(s string) []string {
	var out []string
	for _, l := range strings.Split(s, ",") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// isLoopback reports whether every address hostport resolves to is a loopback
// one. An empty host (":8101") or a wildcard (0.0.0.0, ::) listens on all
// interfaces, so is not.
func isLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil || host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return false
		}
	}
	return true
}
