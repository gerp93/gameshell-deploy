package backend

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gameshell-deploy-gui/allowlist"
	"gameshell-deploy-gui/deployconf"
	"gameshell-deploy-gui/paths"
	"gameshell-deploy-gui/reaper"
	"gameshell-deploy-gui/scriptrunner"
)

// refusedNames are what a hijacked browser session might try.
var refusedNames = []string{
	"evil", "Card-Judge", " card-judge", "card-judge ", "card-judge/x", "../card-judge",
	"card-judge\nevil", "card-*", "", "..",
}

type exits struct {
	mu     sync.Mutex
	events []string
}

func (e *exits) emit(event string, payload any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if info, ok := payload.(scriptrunner.ExitInfo); ok {
		e.events = append(e.events, event+": "+info.Err)
	}
}

func (e *exits) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.events...)
}

// auditedApp is a web App with an allow list of the three apps and an audit log.
func auditedApp(t *testing.T) (*App, *exits, *bytes.Buffer, string) {
	t.Helper()
	app, _ := webApp(t, map[string]string{"GPG_PASSPHRASE": secretValue, "DEPLOY_SQL_PASSWORD": secretValue})
	buf := &bytes.Buffer{}
	dir := t.TempDir()
	app.opts.Allowed = allowlist.New("card-judge", "timeline-trivia", "track-timeline")
	app.opts.Audit = &reaper.Sink{Dir: dir, Logger: log.New(buf, "", 0)}
	ex := &exits{}
	app.opts.Emit = ex.emit
	return app, ex, buf, dir
}

func TestWebRefusesAppsOffTheListAtEveryEntryPoint(t *testing.T) {
	app, ex, buf, dir := auditedApp(t)
	scoped := app.ForLogin("kaleb@github").(*App)
	ops := app.opts.OpsDir

	for _, name := range refusedNames {
		calls := map[string]func() error{
			"CheckRedeploy":        func() error { _, err := scoped.CheckRedeploy(ops, name); return err },
			"ListAvailableTiers":   func() error { _, err := scoped.ListAvailableTiers(ops, name, ""); return err },
			"ListAvailableRegions": func() error { _, err := scoped.ListAvailableRegions(ops, name); return err },
			"RunFunnel":            func() error { _, err := scoped.RunFunnel(ops, name, "status"); return err },
			"LoadDeployConf":       func() error { _, err := scoped.LoadDeployConf(ops, name); return err },
			"CreateDeployConf":     func() error { return scoped.CreateDeployConf(ops, name, deployconf.DeployConf{}) },
			"DeleteGame":           func() error { return scoped.DeleteGame(ops, name) },
			"HasBackups":           func() error { _, err := scoped.HasBackups(ops, name); return err },
			"RenameGame":           func() error { return scoped.RenameGame(ops, "card-judge", name) },
			"CheckGameStatus":      func() error { _, err := scoped.CheckGameStatus(ops, name); return err },
			"ListGameStatuses":     func() error { _, err := scoped.ListGameStatuses(ops, []string{name}); return err },
			"CheckExtraSecret":     func() error { _, err := scoped.CheckExtraSecret(ops, name, "X", "v"); return err },
		}
		for entry, call := range calls {
			if entry == "RenameGame" && app.opts.Allowed.Allows(strings.TrimSpace(name)) {
				continue // RenameGame has always trimmed the new name, so this is a rename to itself
			}
			if err := call(); err == nil {
				t.Errorf("%s accepted %q", entry, name)
			}
		}
	}
	// Nothing was created.
	if _, err := os.Stat(filepath.Join(ops, "games", "evil")); err == nil {
		t.Error("a game folder for a refused app was created")
	}

	// The three script starters report the refusal as the run's result and never
	// start a script (that would also fail loudly: the ops dir holds stubs).
	scoped.RunCreate(scriptrunner.CreateRequest{AppName: "evil"}, nil)
	scoped.RunDelete(scriptrunner.DeleteRequest{AppName: "evil"}, nil)
	scoped.RunRedeploy(scriptrunner.RedeployRequest{AppName: "evil"}, nil)
	got := ex.list()
	if len(got) != 3 {
		t.Fatalf("exit events = %v", got)
	}
	for _, g := range got {
		if !strings.Contains(g, "not on the allowed-apps list") {
			t.Errorf("event %q", g)
		}
	}

	// Every refusal is in the process log and the file, naming who and where.
	file, _ := os.ReadFile(filepath.Join(dir, reaper.FileName))
	for _, text := range []string{string(file), buf.String()} {
		for _, entry := range []string{"RunCreate", "RunDelete", "RunRedeploy", "RunFunnel", "DeleteGame", "ListAvailableTiers", "CheckRedeploy"} {
			if !strings.Contains(text, `"id":"`+entry+`"`) {
				t.Errorf("no refusal line for %s", entry)
			}
		}
		if !strings.Contains(text, `"login":"kaleb@github"`) || !strings.Contains(text, `"name":"evil"`) || !strings.Contains(text, `"outcome":"refused"`) {
			t.Errorf("refusal lines lack login/name/outcome:\n%s", text)
		}
		if strings.Contains(text, secretValue) {
			t.Error("a secret reached the refusal log")
		}
	}
	st := app.opts.Audit.RecentWhere(1000, reaper.IsRefusal)
	if len(st) < len(refusedNames) {
		t.Errorf("only %d refusals recorded", len(st))
	}
	for _, e := range st {
		if strings.ContainsAny(e.Name, "\n") {
			t.Errorf("unsafe name in the log: %q", e.Name)
		}
	}
}

func TestWebAllowsTheListedApps(t *testing.T) {
	app, _, buf, _ := auditedApp(t)
	for _, name := range []string{"card-judge", "timeline-trivia", "track-timeline"} {
		if err := app.checkApp(name); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
		if err := app.checkGame(name); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	if strings.Contains(buf.String(), "refused") {
		t.Errorf("allowed apps were logged as refusals:\n%s", buf.String())
	}
}

func TestWebListGamesHidesOtherFolders(t *testing.T) {
	app, _, _, _ := auditedApp(t)
	ops := app.opts.OpsDir
	for _, d := range []string{"card-judge", "evil", "track-timeline", "Other"} {
		if err := os.MkdirAll(filepath.Join(paths.GamesDir(ops), d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	games, err := app.ListGames(ops)
	if err != nil || strings.Join(games, ",") != "card-judge,track-timeline" {
		t.Errorf("games = %v %v", games, err)
	}
	// The desktop app lists every folder, as before.
	all, _ := New(Options{}).ListGames(ops)
	if len(all) != 4 {
		t.Errorf("desktop games = %v", all)
	}
}

// The desktop app refuses the same apps at the entry points that start scripts,
// and keeps working for the listed ones, reading the same list from the ops dir.
func TestDesktopUsesTheSameList(t *testing.T) {
	ops := t.TempDir()
	os.MkdirAll(filepath.Join(ops, "templates"), 0o755)
	shipped, err := os.ReadFile(filepath.Join("..", "..", "templates", "allowed-apps"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(ops, "templates", "allowed-apps"), shipped, 0o644)

	env := map[string]string{}
	ex := &exits{}
	desktop := New(Options{Emit: ex.emit, LookupEnv: func(k string) string { return env[k] }})
	desktop.opts.OpsDir = ops // the desktop learns it per call; the list loader needs it here

	for _, name := range []string{"card-judge", "timeline-trivia", "track-timeline"} {
		if err := desktop.checkApp(name); err != nil {
			t.Errorf("desktop refused %s: %v", name, err)
		}
	}
	for _, name := range refusedNames {
		if desktop.checkApp(name) == nil {
			t.Errorf("desktop accepted %q", name)
		}
	}
	desktop.RunCreate(scriptrunner.CreateRequest{AppName: "evil", OpsDir: ops}, nil)
	if got := ex.list(); len(got) != 1 || !strings.Contains(got[0], "allowed-apps") {
		t.Errorf("events = %v", got)
	}
	// Other (non script) entry points are as open as before on the desktop.
	if err := desktop.checkGame("evil"); err != nil {
		t.Errorf("checkGame should stay a no-op on the desktop: %v", err)
	}

	// The operator's environment replaces the list, here and in the scripts.
	env[allowlist.Env] = "evil"
	if desktop.checkApp("evil") != nil || desktop.checkApp("card-judge") == nil {
		t.Error("the environment override did not apply")
	}
}

func TestListFromMissingFileRefusesEverything(t *testing.T) {
	desktop := New(Options{LookupEnv: func(string) string { return "" }})
	desktop.opts.OpsDir = t.TempDir()
	if desktop.checkApp("card-judge") == nil {
		t.Error("an unreadable list must refuse everything")
	}
}
