// Package backend is the application logic behind both front ends: the Wails
// desktop app (main.go) and the headless web server (cmd/web). Its exported
// methods are what the frontend calls — as window.go.main.App.<Method> on
// desktop, and as POST /api/<Method> in the browser (see package web).
//
// The two front ends differ only in the Options they pass to New. In web mode
// (Options.Web) the server is reached by a browser, which is not trusted with
// the machine: the ops directory is pinned, game names are checked before they
// become path segments, and operator secrets come from this process's
// environment only — never from, and never back to, the browser.
package backend

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gerp93/KVG_Standards/packages/go/kvgupdate"

	"gameshell-deploy-gui/allowlist"
	"gameshell-deploy-gui/deployconf"
	"gameshell-deploy-gui/holocron"
	"gameshell-deploy-gui/paths"
	"gameshell-deploy-gui/platform"
	"gameshell-deploy-gui/preflight"
	"gameshell-deploy-gui/reaper"
	"gameshell-deploy-gui/scriptrunner"
	"gameshell-deploy-gui/secretcheck"
	"gameshell-deploy-gui/secrets"
	"gameshell-deploy-gui/settings"
)

// updateRepo/updateAppName identify this app to kvgupdate — see
// CheckForUpdate/ApplyUpdate below and Options.Version for the current
// limitation on knowing our own running version.
const (
	updateRepo    = "gerp93/gameshell-deploy"
	updateAppName = "gameshell-deploy-gui"
)

// SecretPlaceholder stands in for a secret's value wherever the web mode would
// otherwise show it to the browser. The frontend treats it as "a value is set"
// (the fields are read-only there); the real value is read from the
// environment when a script is started.
const SecretPlaceholder = "(set on the server)"

// Options configures an App.
type Options struct {
	// Version is the build's version (see appVersion in main.go).
	Version string
	// Emit delivers a script's log/exit events to the frontend:
	// "create:log" / "create:exit" and so on, payload a scriptrunner.LogLine or
	// ExitInfo. Required.
	Emit func(event string, payload any)
	// Context returns the context used for network checks. Nil means
	// context.Background().
	Context func() context.Context

	// Web switches on the browser-facing rules described in the package comment.
	Web bool
	// OpsDir is the gameshell-deploy checkout (scripts and templates) a web App
	// works on. Required with Web; ignored otherwise, where the frontend asks
	// GetOpsDir and passes the answer back.
	OpsDir string
	// LookupEnv reads one operator secret. Nil means platform.LookupEnv.
	LookupEnv func(name string) string
	// SecretsSource says in plain words where the server's secrets come from
	// ("Infisical vault: project gameshell, environment prod, path /"). Web only;
	// shown in the UI so it can point at the place to edit them. Empty means
	// "the server's environment".
	SecretsSource string
	// SecretsPath is where each secret sits, as a prefix the UI puts in front of
	// the secret's name to show its exact place ("gameshell/prod", giving
	// "gameshell/prod/DEPLOY_SQL_USER"). Web only; empty means the UI shows
	// SecretsSource beside each secret instead.
	SecretsPath string
	// Reload makes the server restart so its secrets are read again (the web
	// command exits and its supervisor starts it). Web only; nil means the UI
	// offers no reload button.
	Reload func()
	// Reaper is the DigitalOcean reaper (package reaper). Web only: only the
	// headless web server builds one, so the desktop app never reaps anything.
	// Nil means no reaper, and the UI shows nothing.
	Reaper *reaper.Reaper
	// Allowed is the allowed-apps list (package allowlist). Nil means it is read
	// from the ops directory (and the environment) on each use, which is what the
	// desktop app does since it only learns its ops directory when asked.
	Allowed *allowlist.List
	// Audit receives a line for every request the allowed-apps list refuses
	// (the web server passes the reaper's log). Nil logs nothing.
	Audit *reaper.Sink
}

// App is the bound backend. Its exported methods are the whole API surface.
type App struct {
	opts Options
	// login is who asked, for the one request this copy of the App serves (see
	// ForLogin); empty on the desktop app.
	login string
	// drain is scriptrunner.Drain; a field so tests don't flip the process-wide flag.
	drain func() bool
}

// New returns an App.
func New(opts Options) *App {
	if opts.Emit == nil {
		opts.Emit = func(string, any) {}
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = platform.LookupEnv
	}
	return &App{opts: opts, drain: scriptrunner.Drain}
}

// ForLogin returns a copy of the App that knows who is asking, so a refusal can
// name them. The web server calls it for each request with the login that
// `tailscale serve` set; it is not part of the API the browser can call.
func (a *App) ForLogin(login string) any {
	c := *a
	c.login = login
	return &c
}

func (a *App) context() context.Context {
	if a.opts.Context != nil {
		if ctx := a.opts.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func errWebDisabled(what string) error {
	return fmt.Errorf("%s is not available in the web UI", what)
}

// gameNamePattern is what a games/ folder name looks like. Web mode only: the
// name is joined onto a path and handed to a script as an argument, so it must
// not be able to climb out of games/ or look like a flag.
var gameNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// pin returns the ops directory to use: the server's own in web mode, whatever
// the frontend passed otherwise.
func (a *App) pin(opsDir string) string {
	if a.opts.Web {
		return a.opts.OpsDir
	}
	return opsDir
}

// checkGame rejects unusable game names in web mode. A no-op on desktop, where
// the operator is the one typing into their own checkout.
//
// In web mode it also enforces the allowed-apps list: a game name becomes a path
// and a script argument, so a name that is not on the list goes no further. That
// is the web server's own line of defence; the scripts check the same list too.
func (a *App) checkGame(names ...string) error {
	if !a.opts.Web {
		return nil
	}
	for _, name := range names {
		if err := validGameName(name); err != nil {
			a.audit(name, "not a valid game name")
			return err
		}
	}
	return a.enforceAllowed(names)
}

// validGameName is the shape check on a name that becomes a path segment.
func validGameName(name string) error {
	if !gameNamePattern.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid game name: %q", name)
	}
	return nil
}

// checkApp is checkGame for the entry points that start one of the scripts. It
// enforces the allowed-apps list on the desktop app as well (where checkGame
// leaves the operator's own checkout alone), so both front ends refuse the same
// apps the scripts would.
func (a *App) checkApp(names ...string) error {
	if a.opts.Web {
		return a.checkGame(names...)
	}
	return a.enforceAllowed(names)
}

// allowList is the list in force: the one the server loaded at startup, else
// whatever the ops directory and the environment say now. A list that cannot be
// read is empty, so everything is refused.
func (a *App) allowList() *allowlist.List {
	if a.opts.Allowed != nil {
		return a.opts.Allowed
	}
	l, _ := allowlist.Load(a.opts.OpsDir, a.opts.LookupEnv)
	return l
}

// entryPoint names the exported App method that called into the check, for the
// refusal log ("RunCreate", "DeleteGame", ...).
func entryPoint() string {
	pcs := make([]uintptr, 12)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		if m := appMethod.FindStringSubmatch(f.Function); m != nil {
			return m[1]
		}
		if !more {
			return "unknown"
		}
	}
}

var appMethod = regexp.MustCompile(`\(\*App\)\.([A-Z]\w*)`)

// audit writes one refusal line (time, entry point, requested name, login) to
// the process log and the reaper's log file. Never a request body or a secret.
func (a *App) audit(name, reason string) {
	if a.opts.Audit != nil {
		a.opts.Audit.Refusal(time.Now(), entryPoint(), name, a.login, reason)
	}
}

// enforceAllowed refuses (and logs) the first name that is not on the list.
func (a *App) enforceAllowed(names []string) error {
	list := a.allowList()
	for _, name := range names {
		if err := list.Check(name); err != nil {
			a.audit(name, "not on the allowed-apps list")
			return err
		}
	}
	return nil
}

// --- settings / ops repo / game repo -----------------------------------

// LoadSettings returns the persisted operator preferences (last app name).
// Never contains secrets.
func (a *App) LoadSettings() (settings.Settings, error) {
	s, err := settings.Load()
	if a.opts.Web {
		// There is no keyring on the server, so nothing is ever "remembered".
		s.RememberSecrets = false
	}
	return s, err
}

// GetOpsDir locates the gameshell-deploy checkout this GUI is running from
// — it's always the checkout containing the running executable (gui is
// built and run from inside it, normally at gui/build/bin/), never a
// user-picked folder, since games/ is expected to live right alongside
// create.sh/delete.sh in the same checkout as the GUI itself.
func (a *App) GetOpsDir() (string, error) {
	if a.opts.Web {
		return a.opts.OpsDir, nil
	}
	return FindOpsDir("")
}

// FindOpsDir finds the gameshell-deploy checkout containing the running
// executable (or, when startDir is not empty, startDir), looking upward a few
// levels.
func FindOpsDir(startDir string) (string, error) {
	dir := startDir
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		dir = filepath.Dir(exe)
	}
	start := dir
	for i := 0; i < 6; i++ {
		if ValidateOpsDir(dir) == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("could not find a gameshell-deploy checkout (create.sh, delete.sh, templates/, deploy.conf.template) above %s", start)
}

// OpenOpsDir opens opsDir in the host's file manager (Explorer/Finder), so
// the operator can inspect games/, backups/, etc. directly.
func (a *App) OpenOpsDir(opsDir string) error {
	if a.opts.Web {
		return errWebDisabled("opening a folder")
	}
	return platform.OpenFolder(opsDir)
}

// ValidateOpsDir reports whether dir looks like a gameshell-deploy checkout.
func ValidateOpsDir(dir string) error {
	required := []string{
		"create.sh",
		"delete.sh",
		filepath.Join("lib", "common.sh"),
		filepath.Join("targets", "digitalocean.sh"),
		filepath.Join("templates", "setup.sh"),
		filepath.Join("templates", "spec.yaml"),
		filepath.Join("deploy.conf.template"),
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			return fmt.Errorf("%s not found under %s — is this a gameshell-deploy checkout?", rel, dir)
		}
	}
	return nil
}

// ListGames returns the app names under opsDir/games/ (each a subdirectory
// holding that game's deploy.conf and backups/), sorted alphabetically.
func (a *App) ListGames(opsDir string) ([]string, error) {
	opsDir = a.pin(opsDir)
	entries, err := os.ReadDir(paths.GamesDir(opsDir))
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	names := []string{}
	var list *allowlist.List
	if a.opts.Web {
		list = a.allowList() // other folders stay on disk but the web UI never offers them
	}
	for _, e := range entries {
		if e.IsDir() && (list == nil || list.Allows(e.Name())) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// SelectApp remembers appName as the last-used app for next time.
func (a *App) SelectApp(appName string) error {
	s, err := settings.Load()
	if err != nil {
		return err
	}
	s.LastAppName = appName
	return settings.Save(s)
}

// SetTheme remembers the operator's chosen UI theme (a data-theme slug, or
// "" for the default) for next time.
func (a *App) SetTheme(theme string) error {
	s, err := settings.Load()
	if err != nil {
		return err
	}
	s.Theme = theme
	return settings.Save(s)
}

// SetRememberSecrets stores the opt-in to keep SQL/API/GPG secrets in the
// OS keyring. This flag is not a secret; the values themselves never land
// in settings.json.
func (a *App) SetRememberSecrets(remember bool) error {
	if a.opts.Web {
		return errWebDisabled("remembering secrets (there is no keyring on the server)")
	}
	s, err := settings.Load()
	if err != nil {
		return err
	}
	s.RememberSecrets = remember
	return settings.Save(s)
}

// LoadSecrets reads SQL/GPG/extra values from both the environment (same
// names as the CLI) and the OS keyring, without picking a winner — see
// secrets.LoadedSecrets. The GUI decides per field: use whichever side has
// a value, or offer a choice when both do and disagree.
//
// In web mode only the environment exists, and its values are replaced by
// SecretPlaceholder: the browser learns which secrets are set, never what they
// are.
func (a *App) LoadSecrets(extraNames []string) (secrets.LoadedSecrets, error) {
	if a.opts.Web {
		env := a.envSecrets(extraNames)
		mask := func(v string) string {
			if v == "" {
				return ""
			}
			return SecretPlaceholder
		}
		masked := secrets.Bundle{
			SQLUser:       mask(env.SQLUser),
			SQLPassword:   mask(env.SQLPassword),
			GPGPassphrase: mask(env.GPGPassphrase),
		}
		for _, ev := range env.ExtraEnv {
			masked.ExtraEnv = append(masked.ExtraEnv, secrets.ExtraEnvVar{Key: ev.Key, Value: SecretPlaceholder})
		}
		return secrets.LoadedSecrets{Env: masked}, nil
	}
	env := secrets.FromEnv(extraNames)
	stored, err := secrets.Load(extraNames)
	if err != nil {
		return secrets.LoadedSecrets{Env: env}, nil
	}
	return secrets.LoadedSecrets{Env: env, Keyring: stored}, nil
}

// envSecrets is secrets.FromEnv through Options.LookupEnv.
func (a *App) envSecrets(extraNames []string) secrets.Bundle {
	b := secrets.Bundle{
		SQLUser:       a.opts.LookupEnv("DEPLOY_SQL_USER"),
		SQLPassword:   a.opts.LookupEnv("DEPLOY_SQL_PASSWORD"),
		GPGPassphrase: a.opts.LookupEnv("GPG_PASSPHRASE"),
	}
	for _, name := range extraNames {
		if v := a.opts.LookupEnv(name); v != "" {
			b.ExtraEnv = append(b.ExtraEnv, secrets.ExtraEnvVar{Key: name, Value: v})
		}
	}
	return b
}

// SaveSecrets writes non-empty fields to the OS keyring. Empty fields are
// left unchanged so a blank box doesn't wipe a previously saved value.
func (a *App) SaveSecrets(bundle secrets.Bundle) error {
	if a.opts.Web {
		return errWebDisabled("saving secrets (there is no keyring on the server)")
	}
	return secrets.Save(bundle)
}

// ForgetSecrets removes SQL/GPG secrets and the extra names listed.
func (a *App) ForgetSecrets(extraNames []string) error {
	if a.opts.Web {
		return errWebDisabled("forgetting saved secrets (there is no keyring on the server)")
	}
	return secrets.Forget(extraNames)
}

func gameConfigDir(opsDir, appName string) string {
	return paths.GameDir(opsDir, appName)
}

// HasBackups reports whether games/appName/backups contains at least one
// *.gpg file, mirroring create.sh's own check — surfaced earlier in the UI
// instead of failing deep into a run.
func (a *App) HasBackups(opsDir, appName string) (bool, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return false, err
	}
	matches, err := filepath.Glob(filepath.Join(gameConfigDir(opsDir, appName), "backups", "*.gpg"))
	if err != nil {
		return false, err
	}
	return len(matches) > 0, nil
}

// OpenBackupsFolder opens games/appName/backups in the host's file manager,
// creating it first if it doesn't exist yet (e.g. a brand new game with no
// backups taken).
func (a *App) OpenBackupsFolder(opsDir, appName string) error {
	if a.opts.Web {
		return errWebDisabled("opening a folder")
	}
	dir := filepath.Join(gameConfigDir(opsDir, appName), "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return platform.OpenFolder(dir)
}

// RenameGame renames the games/oldName directory to games/newName, moving
// its deploy.conf and backups with it. This changes only the folder name the
// sidebar lists — deploy.conf's own APP_NAME (which names the Digital Ocean
// droplet/app) is edited separately in the Config tab, so this is safe to do
// without touching cloud resources. Still refuses while a droplet/app is
// live, since scripts are invoked by folder name and moving it mid-life
// makes the running deployment harder to find.
func (a *App) RenameGame(opsDir, oldName, newName string) error {
	opsDir = a.pin(opsDir)
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("new name cannot be empty")
	}
	// The name becomes a path segment under games/, so anything that could
	// escape that directory or confuse path joining is rejected outright
	// rather than sanitized into something the operator didn't ask for.
	if strings.ContainsAny(newName, `/\`) || newName == "." || newName == ".." {
		return fmt.Errorf("invalid game name: %s", newName)
	}
	if err := a.checkGame(oldName, newName); err != nil {
		return err
	}
	if newName == oldName {
		return nil
	}

	confResult, err := a.LoadDeployConf(opsDir, oldName)
	if err != nil {
		return err
	}
	if confResult.Found {
		status, err := a.gameStatus(opsDir, oldName, confResult.Conf)
		if err != nil {
			return fmt.Errorf("could not verify the deployment's status before renaming: %w", err)
		}
		if status.DropletExists || status.AppExists {
			return fmt.Errorf("%s is still deployed (a droplet/app on Digital Ocean, or its container/database on the home server) — tear it down before renaming", oldName)
		}
	}

	newPath := gameConfigDir(opsDir, newName)
	if _, err := os.Stat(newPath); err == nil {
		return fmt.Errorf("a game named %s already exists", newName)
	}
	return os.Rename(gameConfigDir(opsDir, oldName), newPath)
}

// DeleteGame permanently removes games/appName — its deploy.conf and any
// locally stored backups — from disk. Refuses while Digital Ocean still
// reports a live droplet/app for it: deleting the local config first would
// destroy the only record of what still needs tearing down on DO.
func (a *App) DeleteGame(opsDir, appName string) error {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return err
	}
	confResult, err := a.LoadDeployConf(opsDir, appName)
	if err != nil {
		return err
	}
	if confResult.Found {
		status, err := a.gameStatus(opsDir, appName, confResult.Conf)
		if err != nil {
			return fmt.Errorf("could not verify the deployment's status before deleting: %w", err)
		}
		if status.DropletExists || status.AppExists {
			return fmt.Errorf("%s is still deployed (a droplet/app on Digital Ocean, or its container/database on the home server) — tear it down first", appName)
		}
	}
	return os.RemoveAll(gameConfigDir(opsDir, appName))
}

// --- deploy.conf editor ---------------------------------------------------

// DeployConfResult wraps DeployConf with a Found flag so the frontend can
// distinguish "no deploy.conf yet" from a zero-valued one.
type DeployConfResult struct {
	Found bool                  `json:"found"`
	Conf  deployconf.DeployConf `json:"conf"`
}

func (a *App) LoadDeployConf(opsDir, appName string) (DeployConfResult, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return DeployConfResult{}, err
	}
	path := filepath.Join(gameConfigDir(opsDir, appName), "deploy.conf")
	if !deployconf.Exists(path) {
		return DeployConfResult{Found: false}, nil
	}
	conf, err := deployconf.Load(path)
	if err != nil {
		return DeployConfResult{}, err
	}
	return DeployConfResult{Found: true, Conf: conf}, nil
}

// CreateDeployConf creates games/appName/ (and its backups/ subdirectory),
// copies OpsDir/deploy.conf.template into it, and applies conf's values on
// top of it.
func (a *App) CreateDeployConf(opsDir, appName string, conf deployconf.DeployConf) error {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return err
	}
	if errs := deployconf.Validate(conf); len(errs) > 0 {
		return fmt.Errorf("invalid deploy.conf: %v", errs)
	}
	configDir := gameConfigDir(opsDir, appName)
	if err := os.MkdirAll(filepath.Join(configDir, "backups"), 0o755); err != nil {
		return err
	}
	templatePath := filepath.Join(opsDir, "deploy.conf.template")
	destPath := filepath.Join(configDir, "deploy.conf")
	if err := deployconf.CreateFromTemplate(templatePath, destPath); err != nil {
		return err
	}
	return deployconf.Save(destPath, conf)
}

func (a *App) SaveDeployConf(opsDir, appName string, conf deployconf.DeployConf) error {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return err
	}
	if errs := deployconf.Validate(conf); len(errs) > 0 {
		return fmt.Errorf("invalid deploy.conf: %v", errs)
	}
	return deployconf.Save(filepath.Join(gameConfigDir(opsDir, appName), "deploy.conf"), conf)
}

// CheckExtraSecret tests one extra secret (by its resolved env var name)
// against the SECRET_CHECK_* line in the game's deploy.conf, if any. The
// deploy.conf lookup happens here rather than in the frontend so the request
// the key is sent in comes from the file on disk, not from the caller. Status
// "none" means no check is configured for this secret. In web mode value is
// ignored: the key tested is the one in this process's environment.
func (a *App) CheckExtraSecret(opsDir, appName, envName, value string) (secretcheck.Result, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return secretcheck.Result{}, err
	}
	spec, err := secretCheckSpec(opsDir, appName, envName)
	if err != nil {
		return secretcheck.Result{}, err
	}
	if a.opts.Web {
		value = a.opts.LookupEnv(envName)
		if strings.TrimSpace(spec) != "" && value == "" {
			return secretcheck.Result{Status: secretcheck.Unverified, Detail: envName + " is not set in the server's environment"}, nil
		}
	}
	ctx, cancel := context.WithTimeout(a.context(), 15*time.Second)
	defer cancel()
	return secretcheck.Check(ctx, secretcheck.NewClient(), spec, value), nil
}

// TestSecretCheck runs a check spec the operator is still editing in the
// Config tab (not yet saved to deploy.conf) against a key, so they can see it
// work before saving. Same rules and redaction as CheckExtraSecret; the
// result names the host the key was sent to.
func (a *App) TestSecretCheck(spec, value string) (secretcheck.Result, error) {
	if a.opts.Web {
		return secretcheck.Result{}, errWebDisabled("testing a key typed into the editor (keys are never entered in the browser)")
	}
	ctx, cancel := context.WithTimeout(a.context(), 15*time.Second)
	defer cancel()
	return secretcheck.Check(ctx, secretcheck.NewClient(), spec, value), nil
}

// GetVersion returns the version this build was stamped with (see appVersion
// in main.go) — "0.0.0-dev" for a local build.
func (a *App) GetVersion() string {
	return a.opts.Version
}

// SecretsInfo tells the web UI where the server's secrets live and whether it
// can reload them. On the desktop app it is all zero values and the UI shows
// nothing extra: secrets are typed in and kept in the OS keychain there.
type SecretsInfo struct {
	// Web is true only for the headless web server.
	Web bool `json:"web"`
	// Source is where the secrets come from, in words ("the server's
	// environment" when nothing more specific was configured).
	Source string `json:"source"`
	// Path is the prefix of each secret's place (see Options.SecretsPath); may be empty.
	Path string `json:"path"`
	// CanReload is whether ReloadSecrets works.
	CanReload bool `json:"canReload"`
}

// GetSecretsInfo is described on SecretsInfo.
func (a *App) GetSecretsInfo() SecretsInfo {
	if !a.opts.Web {
		return SecretsInfo{}
	}
	source := strings.TrimSpace(a.opts.SecretsSource)
	if source == "" {
		source = "the server's environment"
	}
	return SecretsInfo{Web: true, Source: source, Path: strings.Trim(strings.TrimSpace(a.opts.SecretsPath), "/"), CanReload: a.opts.Reload != nil}
}

// ReloadSecrets restarts the web server so it reads its secrets again (they are
// loaded once, when it starts). It refuses while a create, delete or redeploy is
// running, and from then on stops new ones from starting, so a run is never cut
// off. The restart happens a moment after the call returns so the browser gets
// its answer first.
func (a *App) ReloadSecrets() error {
	if !a.opts.Web || a.opts.Reload == nil {
		return errWebDisabled("reloading secrets")
	}
	if !a.drain() {
		return fmt.Errorf("a deploy, redeploy or teardown is running; wait for it to finish, then reload")
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		a.opts.Reload()
	}()
	return nil
}

// GetReaperStatus reports the DigitalOcean reaper: its mode, when it last ran
// and will next run, what the last pass found or deleted, and the newest log
// entries. Enabled is false (and the UI draws nothing) on the desktop app and on
// a web server built without a reaper.
func (a *App) GetReaperStatus() reaper.Status {
	if !a.opts.Web || a.opts.Reaper == nil {
		return reaper.Status{}
	}
	return a.opts.Reaper.Status()
}

// RunReaperNow runs one reaper pass immediately, in the configured mode: in
// report mode it only lists what it would delete. It waits for the pass to
// finish and returns the new status.
func (a *App) RunReaperNow() (reaper.Status, error) {
	if !a.opts.Web || a.opts.Reaper == nil {
		return reaper.Status{}, errWebDisabled("the reaper")
	}
	if err := a.opts.Reaper.RunNow(a.context()); err != nil {
		return reaper.Status{}, err
	}
	return a.opts.Reaper.Status(), nil
}

// ConfiguredSecretChecks returns which of envNames (resolved extra env var
// names) have a SECRET_CHECK_* line in the game's deploy.conf, so the UI only
// offers to test keys that can actually be tested.
func (a *App) ConfiguredSecretChecks(opsDir, appName string, envNames []string) ([]string, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(appName); err != nil {
		return nil, err
	}
	configured := []string{}
	for _, name := range envNames {
		spec, err := secretCheckSpec(opsDir, appName, name)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(spec) != "" {
			configured = append(configured, name)
		}
	}
	return configured, nil
}

// secretCheckSpec reads the SECRET_CHECK_* value for one extra env var, or ""
// when the game has no deploy.conf, doesn't list that var, or has no check.
func secretCheckSpec(opsDir, appName, envName string) (string, error) {
	path := filepath.Join(gameConfigDir(opsDir, appName), "deploy.conf")
	if !deployconf.Exists(path) {
		return "", nil
	}
	conf, err := deployconf.Load(path)
	if err != nil {
		return "", err
	}
	checkKey, ok := deployconf.SecretCheckKey(conf, envName)
	if !ok {
		return "", nil
	}
	return deployconf.RawValue(path, checkKey)
}

// --- preflight -------------------------------------------------------------

// RunPreflightChecks verifies the tools are installed and, for every game under
// games/, that its git repos are reachable. With no ops dir (see GetOpsDir) the
// repo checks are skipped.
func (a *App) RunPreflightChecks() preflight.Result {
	opsDir, _ := a.GetOpsDir()
	return preflight.RunChecks(opsDir)
}

// --- deploy / teardown -----------------------------------------------------

// emitter adapts Options.Emit to scriptrunner.Emitter. redact, when set, is
// applied to every log line first.
type emitter struct {
	emit   func(event string, payload any)
	redact func(string) string
}

func (e emitter) EmitLog(event string, line scriptrunner.LogLine) {
	if e.redact != nil {
		line.Text = e.redact(line.Text)
	}
	e.emit(event, line)
}

func (e emitter) EmitExit(event string, info scriptrunner.ExitInfo) {
	if e.redact != nil {
		info.Err = e.redact(info.Err)
	}
	e.emit(event, info)
}

// emitterFor is the emitter for one run. In web mode a run's secret values are
// blanked out of its output as a second line of defence: the scripts do not
// print them, but this is a stream a phone is watching.
func (a *App) emitterFor(secretValues ...string) emitter {
	e := emitter{emit: a.opts.Emit}
	if !a.opts.Web {
		return e
	}
	var values []string
	for _, v := range secretValues {
		if len(strings.TrimSpace(v)) >= 6 {
			values = append(values, v)
		}
	}
	if len(values) > 0 {
		e.redact = func(s string) string {
			for _, v := range values {
				s = strings.ReplaceAll(s, v, "***")
			}
			return s
		}
	}
	return e
}

func (a *App) ListSSHKeys(opsDir string) ([]string, error) {
	return scriptrunner.ListSSHKeys(a.pin(opsDir))
}

// ListAvailableTiers returns the price tiers create.sh reports as available
// in appName's region, so the deploy panel only offers tiers that won't fail
// with a 422 at create time. region is optional — empty uses deploy.conf's
// DROPLET_REGION, anything else checks that region instead.
func (a *App) ListAvailableTiers(opsDir, appName, region string) ([]scriptrunner.TierOption, error) {
	if err := a.checkApp(appName); err != nil {
		return nil, err
	}
	return scriptrunner.ListAvailableTiers(a.pin(opsDir), appName, region)
}

// ListAvailableRegions returns the regions offering at least one price tier,
// for the deploy panel's region override dropdown.
func (a *App) ListAvailableRegions(opsDir, appName string) ([]scriptrunner.RegionOption, error) {
	if err := a.checkApp(appName); err != nil {
		return nil, err
	}
	return scriptrunner.ListAvailableRegions(a.pin(opsDir), appName)
}

// OpenURL opens rawURL in the operator's default browser — used for the
// deployed app's public URL. Only http(s) is accepted: this value comes from
// doctl output rather than being typed here, and handing an arbitrary scheme
// to the OS opener is how a "URL" turns into a launched program. The web UI
// opens links itself, in the browser that is already open.
func (a *App) OpenURL(rawURL string) error {
	if a.opts.Web {
		return errWebDisabled("opening a link on the server")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("refusing to open non-http(s) URL: %s", rawURL)
	}
	return platform.OpenURL(rawURL)
}

// scriptEnvFor is the extra environment a script run needs for game: the home
// server's address and ssh program for a TARGET=holocron game, nothing for a
// DigitalOcean one (or a game without a deploy.conf).
func (a *App) scriptEnvFor(opsDir, game string) ([]string, error) {
	return a.scriptEnvForTarget(opsDir, game, "")
}

// scriptEnvForTarget is scriptEnvFor for a run whose target was overridden on
// the Deploy tab ("" keeps deploy.conf's TARGET). It also refuses an override
// the chosen target can't run with — an unknown name, or the home server for a
// game with no HOLOCRON_HOST_PORT — so the operator gets that reason up front
// (in web mode the browser's value is not trusted either) instead of a script
// error partway in. The override is never written back to deploy.conf: create.sh
// records where the game ended up (games/APP/deployed-to), which status,
// Redeploy, Teardown and Funnel follow.
func (a *App) scriptEnvForTarget(opsDir, game, override string) ([]string, error) {
	override = strings.TrimSpace(override)
	res, err := a.LoadDeployConf(opsDir, game)
	if override != "" {
		if override != "digitalocean" && override != "holocron" {
			return nil, fmt.Errorf("unknown target %q (use digitalocean or holocron)", override)
		}
		if err != nil {
			return nil, err
		}
		if res.Found {
			if errs := deployconf.ValidateTarget(res.Conf, override); len(errs) > 0 {
				return nil, fmt.Errorf("can't deploy to %s: %s. Fix it in the Config tab (Save), or pick the other target", override, strings.Join(errs, "; "))
			}
		}
	}
	holocronRun := res.Conf.IsHolocron()
	if override != "" {
		holocronRun = override == "holocron"
	}
	if err != nil || !res.Found || !holocronRun {
		return nil, nil
	}
	return holocron.ScriptEnv()
}

// CheckHomeServer is the home-server prerequisite check (ssh to the box) on its
// own, for the Deploy tab when the operator picks the home server for a game
// that is saved as DigitalOcean: the Prerequisites bar only runs it for games
// whose deploy.conf says holocron.
func (a *App) CheckHomeServer() preflight.CheckResult {
	return preflight.CheckHolocronBox()
}

// holocronLANURL is the address a home-server game is reachable at on the home
// network, or "" when it is published on the box itself only.
func holocronLANURL(conf deployconf.DeployConf) string {
	if strings.TrimSpace(conf.HolocronBind) != "0.0.0.0" || strings.TrimSpace(conf.HolocronHostPort) == "" {
		return ""
	}
	target, err := holocron.SSHTarget()
	if err != nil {
		return ""
	}
	return "http://" + holocron.Host(target) + ":" + strings.TrimSpace(conf.HolocronHostPort)
}

// gameStatus reads a game's deployed state from wherever it runs: Digital Ocean
// (by its APP_NAME) or the home server (asking funnel.sh). game is the games/
// directory name.
func (a *App) gameStatus(opsDir, game string, conf deployconf.DeployConf) (scriptrunner.StatusResult, error) {
	if !conf.IsHolocron() {
		return scriptrunner.CheckStatus(conf.AppName)
	}
	info, err := scriptrunner.CheckHolocron(opsDir, game)
	if err != nil {
		return scriptrunner.StatusResult{}, err
	}
	return info.StatusResult(holocronLANURL(conf)), nil
}

// CheckGameStatus is CheckStatus for the games/ directory name, so it works for
// games on either target. A game without a deploy.conf reports nothing deployed.
func (a *App) CheckGameStatus(opsDir, game string) (scriptrunner.StatusResult, error) {
	opsDir = a.pin(opsDir)
	res, err := a.LoadDeployConf(opsDir, game)
	if err != nil {
		return scriptrunner.StatusResult{}, err
	}
	if !res.Found {
		return scriptrunner.StatusResult{}, nil
	}
	return a.gameStatus(opsDir, game, res.Conf)
}

// RunFunnel turns Tailscale Funnel on or off for a home-server game (or reports
// it). "on" publishes the game on the internet; the frontend asks the operator
// first. Returns the script's output.
func (a *App) RunFunnel(opsDir, game, action string) (string, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkApp(game); err != nil {
		return "", err
	}
	if a.opts.Web && action != "on" && action != "off" && action != "status" {
		return "", fmt.Errorf("unknown funnel action %q", action)
	}
	res, err := a.LoadDeployConf(opsDir, game)
	if err != nil {
		return "", err
	}
	if !res.Found || !res.Conf.IsHolocron() {
		return "", fmt.Errorf("%s does not run on the home server", game)
	}
	return scriptrunner.RunFunnel(opsDir, game, action)
}

// CheckStatus reports whether appName (deploy.conf's APP_NAME) already has a
// droplet/app on Digital Ocean, so the frontend knows whether it's set up
// for a Deploy or a Teardown.
func (a *App) CheckStatus(appName string) (scriptrunner.StatusResult, error) {
	return scriptrunner.CheckStatus(appName)
}

// ListGameStatuses returns the deployed state of every listed game (names from
// ListGames) for the sidebar. Digital Ocean games are answered from one pair of
// doctl calls; each home-server game asks the box (in parallel). Each game's
// APP_NAME and MAX_UPTIME_HOURS come from its own deploy.conf; a game without
// one is reported with HasConf false rather than failing the batch, and a home
// server that can't be reached marks just those games with an Error.
func (a *App) ListGameStatuses(opsDir string, games []string) ([]scriptrunner.GameStatus, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkGame(games...); err != nil {
		return nil, err
	}
	doRefs := make([]scriptrunner.GameRef, 0, len(games))
	holocronGames := map[string]deployconf.DeployConf{}
	for _, game := range games {
		ref := scriptrunner.GameRef{Game: game}
		path := filepath.Join(gameConfigDir(opsDir, game), "deploy.conf")
		if deployconf.Exists(path) {
			if conf, err := deployconf.Load(path); err == nil && conf.AppName != "" {
				if conf.IsHolocron() {
					holocronGames[game] = conf
					continue
				}
				ref.HasConf = true
				ref.AppName = conf.AppName
				ref.MaxUptimeHours = conf.MaxUptime()
			}
		}
		doRefs = append(doRefs, ref)
	}

	// Digital Ocean is only asked about when some game lives there, so a setup
	// that is all home-server games never needs doctl for the sidebar.
	doStatuses := map[string]scriptrunner.GameStatus{}
	if len(doRefs) > 0 {
		list, err := scriptrunner.ListGameStatuses(doRefs)
		if err != nil && len(holocronGames) == 0 {
			return nil, err
		}
		for _, gs := range list {
			doStatuses[gs.Game] = gs
		}
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	holocronStatuses := map[string]scriptrunner.GameStatus{}
	for game, conf := range holocronGames {
		wg.Add(1)
		go func(game string, conf deployconf.DeployConf) {
			defer wg.Done()
			gs := scriptrunner.GameStatus{Game: game, HasConf: true, MaxUptimeHours: conf.MaxUptime()}
			info, err := scriptrunner.CheckHolocron(opsDir, game)
			if err != nil {
				gs.Error = err.Error()
			} else {
				gs.Status = info.StatusResult(holocronLANURL(conf))
			}
			mu.Lock()
			holocronStatuses[game] = gs
			mu.Unlock()
		}(game, conf)
	}
	wg.Wait()

	out := make([]scriptrunner.GameStatus, 0, len(games))
	for _, game := range games {
		if gs, ok := holocronStatuses[game]; ok {
			out = append(out, gs)
		} else if gs, ok := doStatuses[game]; ok {
			out = append(out, gs)
		} else {
			out = append(out, scriptrunner.GameStatus{Game: game})
		}
	}
	return out, nil
}

// GetBalance returns the Digital Ocean account's month-to-date usage, for the
// header's spend readout.
func (a *App) GetBalance() (scriptrunner.BalanceResult, error) {
	return scriptrunner.GetBalance()
}

// webExtraEnv is the extra secrets a web-mode create run uses, read from this
// process's environment. The browser is never trusted to supply them: it only
// ever saw SecretPlaceholder. Extra secrets are limited to the names the
// game's own deploy.conf declares, so a request cannot ask for an arbitrary
// environment variable (say, the DigitalOcean token) to be copied onto an app.
func (a *App) webExtraEnv(opsDir, game string) []scriptrunner.ExtraEnvVar {
	res, err := a.LoadDeployConf(opsDir, game)
	if err != nil || !res.Found {
		return nil
	}
	var out []scriptrunner.ExtraEnvVar
	for _, name := range deployconf.ExtraEnvNames(res.Conf) {
		if v := a.opts.LookupEnv(name); v != "" {
			out = append(out, scriptrunner.ExtraEnvVar{Key: name, Value: v})
		}
	}
	return out
}

// RunStart is the "run:start" event: a create, delete or redeploy has begun.
// Every open window (a phone and the desktop app watching the same deploy
// server) switches the game to "running" on it, not on the run's first log
// line, which can be a minute away. Params are the non-secret settings the run
// was launched with, as label/value pairs, for the "Run settings" list.
type RunStart struct {
	Kind    string      `json:"kind"`
	AppName string      `json:"appName"`
	Params  [][2]string `json:"params"`
}

// emitStart announces a run. params never hold secret values: the frontend
// sends only "set"/"not set" for those, and in web mode the run's secrets are
// blanked out of them too.
func (a *App) emitStart(kind, appName string, params [][2]string, emit emitter) {
	clean := make([][2]string, 0, len(params))
	for _, p := range params {
		if emit.redact != nil {
			p = [2]string{emit.redact(p[0]), emit.redact(p[1])}
		}
		clean = append(clean, p)
	}
	a.opts.Emit("run:start", RunStart{Kind: kind, AppName: appName, Params: clean})
}

// RunCreate starts create.sh in the background and returns immediately;
// progress and the final result arrive as "create:log" / "create:exit"
// events (see scriptrunner.RunCreate), after a "run:start" event.
func (a *App) RunCreate(req scriptrunner.CreateRequest, params [][2]string) {
	var values []string
	if err := a.checkApp(req.AppName); err != nil {
		a.emitterFor().EmitExit("create:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
		return
	}
	if a.opts.Web {
		req.OpsDir = a.opts.OpsDir
		req.SQLUser = a.opts.LookupEnv("DEPLOY_SQL_USER")
		req.SQLPassword = a.opts.LookupEnv("DEPLOY_SQL_PASSWORD")
		req.GPGPassphrase = a.opts.LookupEnv("GPG_PASSPHRASE")
		req.ExtraEnv = a.webExtraEnv(req.OpsDir, req.AppName)
		values = append(values, req.SQLPassword, req.GPGPassphrase)
		for _, ev := range req.ExtraEnv {
			values = append(values, ev.Value)
		}
	}
	emit := a.emitterFor(values...)
	a.emitStart("create", req.AppName, params, emit)
	go func() {
		req.Target = strings.TrimSpace(req.Target)
		env, err := a.scriptEnvForTarget(req.OpsDir, req.AppName, req.Target)
		if err != nil {
			emit.EmitExit("create:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
			return
		}
		req.ScriptEnv = env
		_ = scriptrunner.RunCreate(req, emit)
	}()
}

// RunDelete starts delete.sh in the background and returns immediately;
// progress and the final result arrive as "delete:log" / "delete:exit"
// events (see scriptrunner.RunDelete), after a "run:start" event.
func (a *App) RunDelete(req scriptrunner.DeleteRequest, params [][2]string) {
	var values []string
	if err := a.checkApp(req.AppName); err != nil {
		a.emitterFor().EmitExit("delete:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
		return
	}
	if a.opts.Web {
		req.OpsDir = a.opts.OpsDir
		req.GPGPassphrase = a.opts.LookupEnv("GPG_PASSPHRASE")
		values = append(values, req.GPGPassphrase)
	}
	emit := a.emitterFor(values...)
	a.emitStart("delete", req.AppName, params, emit)
	go func() {
		env, err := a.scriptEnvFor(req.OpsDir, req.AppName)
		if err != nil {
			emit.EmitExit("delete:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
			return
		}
		req.ScriptEnv = env
		_ = scriptrunner.RunDelete(req, emit)
	}()
}

// RunRedeploy starts redeploy.sh in the background and returns immediately;
// progress and the final result arrive as "redeploy:log" / "redeploy:exit"
// events (see scriptrunner.RunRedeploy), after a "run:start" event.
func (a *App) RunRedeploy(req scriptrunner.RedeployRequest, params [][2]string) {
	var values []string
	if err := a.checkApp(req.AppName); err != nil {
		a.emitterFor().EmitExit("redeploy:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
		return
	}
	if a.opts.Web {
		req.OpsDir = a.opts.OpsDir
		req.GPGPassphrase = a.opts.LookupEnv("GPG_PASSPHRASE")
		values = append(values, req.GPGPassphrase)
	}
	emit := a.emitterFor(values...)
	a.emitStart("redeploy", req.AppName, params, emit)
	go func() {
		env, err := a.scriptEnvFor(req.OpsDir, req.AppName)
		if err != nil {
			emit.EmitExit("redeploy:exit", scriptrunner.ExitInfo{AppName: req.AppName, Code: -1, Err: err.Error()})
			return
		}
		req.ScriptEnv = env
		_ = scriptrunner.RunRedeploy(req, emit)
	}()
}

// CheckRedeploy reports whether appName (the games/ directory name) has code on
// its branch that isn't deployed yet, plus any destructive SQL in it, so the
// GUI can offer a redeploy proactively.
func (a *App) CheckRedeploy(opsDir, appName string) (scriptrunner.RedeployCheck, error) {
	opsDir = a.pin(opsDir)
	if err := a.checkApp(appName); err != nil {
		return scriptrunner.RedeployCheck{}, err
	}
	env, err := a.scriptEnvFor(opsDir, appName)
	if err != nil {
		return scriptrunner.RedeployCheck{}, err
	}
	return scriptrunner.CheckRedeploy(opsDir, appName, env)
}

// CancelRun kills the running script for appName, if any. It does not clean
// up any cloud resources already created — the same caveat as Ctrl-C
// during CLI use.
func (a *App) CancelRun(appName string) bool {
	return scriptrunner.Cancel(appName)
}

// --- self-update -----------------------------------------------------------
//
// See gerp93/KVG_Standards' packages/go/kvgupdate README. As with that
// package generally, the download-extract-replace-relaunch path here has
// not been exercised end-to-end against a real gameshell-deploy release —
// verify it against an actual tagged build before relying on it silently.
// The web UI has no self-update: the server is updated by installing a new
// release over it.

// UpdateInfo reports whether a newer release than the running build is
// available.
type UpdateInfo struct {
	Available bool   `json:"available"`
	Version   string `json:"version"`
}

// CheckForUpdate polls GitHub Releases for a newer gameshell-deploy-gui
// build than the running one. Available is false (no error) when already up to
// date.
func (a *App) CheckForUpdate() (UpdateInfo, error) {
	if a.opts.Web {
		return UpdateInfo{}, errWebDisabled("self-update (install a new release over the server instead)")
	}
	info, err := kvgupdate.CheckForUpdate(updateRepo, updateAppName, a.opts.Version)
	if err != nil || info == nil {
		return UpdateInfo{}, err
	}
	return UpdateInfo{Available: true, Version: info.Version}, nil
}

// ApplyUpdate re-checks for an update, downloads and extracts it, then syncs
// the whole staged package (create.sh, delete.sh, templates/, etc. — not
// just the binary) into this checkout's OpsDir, leaving games/ (operator
// config/backups) untouched, before replacing the running executable and
// relaunching. Does not return on success; the frontend should treat a
// resolved promise here as "something went wrong" (a real update never
// comes back to report success).
func (a *App) ApplyUpdate() error {
	if a.opts.Web {
		return errWebDisabled("self-update (install a new release over the server instead)")
	}
	info, err := kvgupdate.CheckForUpdate(updateRepo, updateAppName, a.opts.Version)
	if err != nil {
		return err
	}
	if info == nil {
		return fmt.Errorf("no update available")
	}
	opsDir, err := a.GetOpsDir()
	if err != nil {
		return err
	}
	stagedDir, err := kvgupdate.DownloadAndExtract(info, updateAppName)
	if err != nil {
		return err
	}
	return kvgupdate.ApplyUpdateAndRestart(stagedDir, updateAppName, opsDir, []string{"games"}) // does not return on success
}
