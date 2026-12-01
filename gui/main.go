package main

import (
	"context"
	"embed"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"gameshell-deploy-gui/backend"
	"gameshell-deploy-gui/connection"
)

//go:embed all:frontend/dist
var assets embed.FS

// appVersion identifies this build for kvgupdate's update check (see
// CheckForUpdate/ApplyUpdate in backend/backend.go). Stamped at build time by
// KVG_Standards' release-go-gui.yml via `-X main.appVersion=vX.Y.Z`.
//
// A build that skips that workflow (a local `wails build`) keeps this
// zero value, which parses as 0.0.0 — lower than any real release tag, so
// CheckForUpdate will always report an update as available, even when
// already current. That's the opposite of "always up to date": it used to
// mean every "Check for Update" click re-applied the latest release,
// whether or not anything had actually changed.
var appVersion = "0.0.0-dev"

// App is the Wails-bound backend: the shared backend.App (every exported
// method of which the frontend calls as window.go.main.App.<Method>) plus the
// desktop window's context. The headless web front end in cmd/web binds the
// same backend.App to HTTP instead.
type App struct {
	*backend.App
	ctx context.Context
	// shell is the "this computer / Holocron" connection choice (connection.go).
	shell *connection.Shell
	// stop ends the loop that keeps the switcher in a server's page.
	stop chan struct{}
}

func NewApp() *App {
	a := &App{stop: make(chan struct{})}
	a.initConnection()
	a.App = backend.New(backend.Options{
		Version: appVersion,
		Emit: func(event string, payload any) {
			runtime.EventsEmit(a.ctx, event, payload)
		},
		Context: func() context.Context { return a.ctx },
	})
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	go a.keepSwitcher(ctx, a.stop)
}

func (a *App) shutdown(context.Context) {
	close(a.stop)
}

func main() {
	app := NewApp()
	if connection.WantsLocal(os.Args[1:]) {
		// The way out of a deploy server page that shows no switcher: start on this
		// computer and remember it. A failure to save still starts on this computer.
		_, _ = app.shell.Select(connection.ScopeLocal)
	}

	err := wails.Run(&options.App{
		Title:  "gameshell-deploy",
		Width:  1024,
		Height: 768,
		AssetServer: &assetserver.Options{
			Assets: assets,
			// Answers the connecting page's endpoints and, in Holocron mode,
			// serves it instead of the bundled UI (see connection.go).
			Middleware: app.shell.Middleware,
		},
		Menu:       app.appMenu(),
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		OnDomReady: app.domReady,
		Bind: []interface{}{
			app,
		},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}
