package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gameshell-deploy-gui/allowlist"
	"gameshell-deploy-gui/deployconf"
	"gameshell-deploy-gui/paths"
	"gameshell-deploy-gui/secrets"
	"gameshell-deploy-gui/settings"
)

// webApp is a web-mode App over a throwaway ops dir and data dir, with the
// given process environment.
func webApp(t *testing.T, env map[string]string) (*App, string) {
	t.Helper()
	ops := t.TempDir()
	for _, rel := range []string{"create.sh", "delete.sh", "lib/common.sh", "targets/digitalocean.sh", "templates/setup.sh", "templates/spec.yaml", "deploy.conf.template"} {
		p := filepath.Join(ops, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# stub\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	if err := paths.SetGamesDir(filepath.Join(data, "games")); err != nil {
		t.Fatal(err)
	}
	settings.SetDir(data)
	t.Cleanup(func() {
		_ = paths.SetGamesDir("")
		settings.SetDir("")
	})
	app := New(Options{
		Version: "v-test",
		Web:     true,
		OpsDir:  ops,
		Allowed: allowlist.New("card-judge", "timeline-trivia", "track-timeline", "newgame", "g"),
		LookupEnv: func(name string) string {
			return env[name]
		},
	})
	return app, ops
}

const secretValue = "hunter2-very-secret"

func TestSecretsInfo(t *testing.T) {
	app, _ := webApp(t, nil)
	if got := app.GetSecretsInfo(); !got.Web || got.Source != "the server's environment" || got.CanReload {
		t.Errorf("web app with nothing configured = %+v", got)
	}
	app.opts.SecretsSource = "Infisical vault: project gameshell, environment prod, path /"
	app.opts.Reload = func() {}
	app.opts.SecretsPath = " /gameshell/prod/ "
	if got := app.GetSecretsInfo(); got.Source != app.opts.SecretsSource || !got.CanReload || got.Path != "gameshell/prod" {
		t.Errorf("web app with a source and reload = %+v", got)
	}
	// The desktop app shows nothing extra.
	if got := New(Options{}).GetSecretsInfo(); got != (SecretsInfo{}) {
		t.Errorf("desktop app must report nothing: %+v", got)
	}
	if err := New(Options{}).ReloadSecrets(); err == nil {
		t.Error("the desktop app has nothing to reload")
	}
}

func TestReloadSecretsRestartsOnce(t *testing.T) {
	app, _ := webApp(t, nil)
	app.drain = func() bool { return true }
	done := make(chan struct{}, 2)
	app.opts.Reload = func() { done <- struct{}{} }
	if err := app.ReloadSecrets(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Reload was never called")
	}
}

func TestWebLoadSecretsNeverReturnsValues(t *testing.T) {
	app, _ := webApp(t, map[string]string{
		"DEPLOY_SQL_USER":     "admin",
		"DEPLOY_SQL_PASSWORD": secretValue,
		"GPG_PASSPHRASE":      secretValue + "-gpg",
		"G_YT_KEY":            secretValue + "-yt",
	})
	got, err := app.LoadSecrets([]string{"G_YT_KEY", "G_UNSET"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env.SQLUser != SecretPlaceholder || got.Env.SQLPassword != SecretPlaceholder || got.Env.GPGPassphrase != SecretPlaceholder {
		t.Errorf("set secrets should show as set: %+v", got.Env)
	}
	if len(got.Env.ExtraEnv) != 1 || got.Env.ExtraEnv[0].Key != "G_YT_KEY" || got.Env.ExtraEnv[0].Value != SecretPlaceholder {
		t.Errorf("extra env = %+v", got.Env.ExtraEnv)
	}
	if got.Keyring.SQLPassword != "" || len(got.Keyring.ExtraEnv) != 0 {
		t.Errorf("the keyring is never read in web mode: %+v", got.Keyring)
	}

	// Unset ones stay empty so the UI can say they are missing.
	empty, _ := webApp(t, nil)
	e, _ := empty.LoadSecrets([]string{"G_YT_KEY"})
	if e.Env.SQLPassword != "" || e.Env.GPGPassphrase != "" || len(e.Env.ExtraEnv) != 0 {
		t.Errorf("unset secrets must read as empty: %+v", e.Env)
	}
}

func TestWebDisablesKeyringAndHostActions(t *testing.T) {
	app, ops := webApp(t, nil)
	checks := map[string]error{
		"SetRememberSecrets": app.SetRememberSecrets(true),
		"SaveSecrets":        app.SaveSecrets(secrets.Bundle{}),
		"ForgetSecrets":      app.ForgetSecrets(nil),
		"OpenOpsDir":         app.OpenOpsDir(ops),
		"OpenBackupsFolder":  app.OpenBackupsFolder(ops, "g"),
		"OpenURL":            app.OpenURL("https://example.com"),
		"ApplyUpdate":        app.ApplyUpdate(),
	}
	for name, err := range checks {
		if err == nil || !strings.Contains(err.Error(), "not available in the web UI") {
			t.Errorf("%s should be refused in web mode, got %v", name, err)
		}
	}
	if _, err := app.CheckForUpdate(); err == nil {
		t.Error("CheckForUpdate should be refused in web mode")
	}
	if _, err := app.TestSecretCheck("https://example.com/{KEY}", "k"); err == nil {
		t.Error("TestSecretCheck takes a typed key, which web mode never accepts")
	}
	s, err := app.LoadSettings()
	if err != nil || s.RememberSecrets {
		t.Errorf("LoadSettings: %+v %v", s, err)
	}
}

func TestWebPinsTheOpsDir(t *testing.T) {
	app, ops := webApp(t, nil)
	if got, err := app.GetOpsDir(); err != nil || got != ops {
		t.Errorf("GetOpsDir = %q, %v", got, err)
	}
	// A browser naming some other directory must not get it listed or written.
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(elsewhere, "games", "stolen"), 0o755); err != nil {
		t.Fatal(err)
	}
	games, err := app.ListGames(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range games {
		if g == "stolen" {
			t.Errorf("ListGames honored a caller-chosen directory")
		}
	}
	conf := deployconf.DeployConf{AppName: "g", EnvVarPrefix: "G", DBName: "g", HTTPPort: "8080", GitRepo: "o/r"}
	if err := app.CreateDeployConf(elsewhere, "newgame", conf); err != nil {
		t.Fatalf("CreateDeployConf: %v", err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "games", "newgame")); err == nil {
		t.Errorf("CreateDeployConf wrote into a caller-chosen directory")
	}
	if _, err := os.Stat(filepath.Join(paths.GamesDir(ops), "newgame", "deploy.conf")); err != nil {
		t.Errorf("deploy.conf should be under the data dir's games/: %v", err)
	}
	listed, _ := app.ListGames("")
	if len(listed) != 1 || listed[0] != "newgame" {
		t.Errorf("ListGames = %v", listed)
	}
	if found, err := app.LoadDeployConf("/anywhere", "newgame"); err != nil || !found.Found {
		t.Errorf("LoadDeployConf = %+v, %v", found, err)
	}
}

func TestWebRejectsUnsafeGameNames(t *testing.T) {
	app, ops := webApp(t, nil)
	bad := []string{"", "..", ".", "../x", "a/b", `a\b`, "-rf", "--yes", ".hidden", "a..b", "with space", "a\nb"}
	for _, name := range bad {
		if _, err := app.LoadDeployConf(ops, name); err == nil {
			t.Errorf("LoadDeployConf accepted %q", name)
		}
		if err := app.DeleteGame(ops, name); err == nil {
			t.Errorf("DeleteGame accepted %q", name)
		}
		if _, err := app.HasBackups(ops, name); err == nil {
			t.Errorf("HasBackups accepted %q", name)
		}
		if err := app.CreateDeployConf(ops, name, deployconf.DeployConf{}); err == nil {
			t.Errorf("CreateDeployConf accepted %q", name)
		}
		if _, err := app.CheckGameStatus(ops, name); err == nil {
			t.Errorf("CheckGameStatus accepted %q", name)
		}
		if _, err := app.CheckRedeploy(ops, name); err == nil {
			t.Errorf("CheckRedeploy accepted %q", name)
		}
	}
	if _, err := app.ListGameStatuses(ops, []string{"ok", "../no"}); err == nil {
		t.Errorf("ListGameStatuses accepted a bad name in the list")
	}
	for _, name := range []string{"card-judge", "timeline-trivia", "track_timeline", "g1", "v1.2"} {
		if err := validGameName(name); err != nil {
			t.Errorf("validGameName rejected %q: %v", name, err)
		}
	}
	// And nothing was created or removed outside games/.
	if entries, _ := os.ReadDir(ops); len(entries) != 6 {
		t.Errorf("ops dir changed: %d entries", len(entries))
	}
}

func TestDesktopDoesNotRestrictNames(t *testing.T) {
	app := New(Options{})
	if err := app.checkGame("../anything"); err != nil {
		t.Errorf("desktop mode should not apply web-only name checks: %v", err)
	}
	if got := app.pin("/some/dir"); got != "/some/dir" {
		t.Errorf("desktop mode keeps the caller's ops dir, got %q", got)
	}
}

func TestWebCheckExtraSecretReadsTheEnvironment(t *testing.T) {
	app, ops := webApp(t, nil) // the key is not set
	conf := deployconf.DeployConf{
		AppName: "g", EnvVarPrefix: "G", DBName: "g", HTTPPort: "8080", GitRepo: "o/r",
		ExtraEnvVars: "+YT_KEY",
		SecretChecks: []deployconf.SecretCheck{{Name: "YT_KEY", Spec: "https://example.invalid/check?key={KEY}"}},
	}
	if err := app.CreateDeployConf(ops, "g", conf); err != nil {
		t.Fatal(err)
	}
	res, err := app.CheckExtraSecret(ops, "g", "G_YT_KEY", secretValue)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "unverified" || !strings.Contains(res.Detail, "not set in the server's environment") {
		t.Errorf("unset key: %+v", res)
	}
	if strings.Contains(res.Detail, secretValue) || strings.Contains(res.Host+res.Detail, secretValue) {
		t.Errorf("the browser-supplied value must not be used or echoed: %+v", res)
	}
}

func TestExtraEnvNames(t *testing.T) {
	got := deployconf.ExtraEnvNames(deployconf.DeployConf{EnvVarPrefix: "G", ExtraEnvVars: "+YT_KEY, PLAIN +"})
	if strings.Join(got, ",") != "G_YT_KEY,PLAIN" {
		t.Errorf("ExtraEnvNames = %v", got)
	}
}

func TestWebRunOutputIsRedacted(t *testing.T) {
	app, _ := webApp(t, nil)
	var seen []string
	app.opts.Emit = func(event string, payload any) {
		seen = append(seen, event)
	}
	e := app.emitterFor(secretValue, "short", "")
	got := e.redact("password is " + secretValue + " and short stays")
	if strings.Contains(got, secretValue) || !strings.Contains(got, "***") || !strings.Contains(got, "short stays") {
		t.Errorf("redact = %q", got)
	}
	desktop := New(Options{}).emitterFor(secretValue)
	if desktop.redact != nil {
		t.Errorf("desktop output is passed through unchanged")
	}
}

func TestTargetOverrideIsValidatedAgainstTheChosenTarget(t *testing.T) {
	app, ops := webApp(t, nil)
	conf := deployconf.DeployConf{AppName: "g", EnvVarPrefix: "G", DBName: "g", HTTPPort: "8080", GitRepo: "o/g"}
	if err := app.CreateDeployConf(ops, "g", conf); err != nil {
		t.Fatal(err)
	}

	// A game saved for DigitalOcean can't be sent to the home server for one
	// run without a HOLOCRON_HOST_PORT: the reason comes back up front.
	_, err := app.scriptEnvForTarget(ops, "g", "holocron")
	if err == nil || !strings.Contains(err.Error(), "HOLOCRON_HOST_PORT") {
		t.Errorf("holocron override without a host port: err = %v", err)
	}
	if _, err := app.scriptEnvForTarget(ops, "g", "mars"); err == nil {
		t.Errorf("unknown override should be refused")
	}
	// Overriding to DigitalOcean (or not overriding) needs no home-server env.
	if env, err := app.scriptEnvForTarget(ops, "g", "digitalocean"); err != nil || env != nil {
		t.Errorf("digitalocean override: env = %v, err = %v", env, err)
	}
	if env, err := app.scriptEnvForTarget(ops, "g", ""); err != nil || env != nil {
		t.Errorf("no override: env = %v, err = %v", env, err)
	}

	// The override is for one run: deploy.conf is untouched by all of the above.
	res, err := app.LoadDeployConf(ops, "g")
	if err != nil || res.Conf.Target != "" || res.Conf.HolocronHostPort != "" {
		t.Errorf("deploy.conf changed: %+v, err = %v", res.Conf, err)
	}
}
