package main

// The desktop window's connection choice: this computer (the bundled UI) or the
// Holocron-hosted web UI. The logic lives in package connection; this file is the
// Wails wiring (menu, window navigation, the bound methods the bundled UI calls).
//
// In Holocron mode the webview is navigated to the Holocron's origin. Wails
// refuses bridge messages from any origin but its own, so that page can call none
// of the Go methods bound here. Wails v2 has no navigation or new-window hook, so
// links that leave the Holocron are caught by a small script injected into the
// page (connection.GuardScript) that asks the shell to open them in the browser.

import (
	"context"
	goruntime "runtime"

	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"gameshell-deploy-gui/connection"
)

// appBase is the app's own origin as the webview sees it (the start URL Wails
// uses): the host the shell's endpoints are reached on.
func appBase() string {
	if goruntime.GOOS == "windows" {
		return "http://wails.localhost"
	}
	return "wails://wails"
}

func (a *App) initConnection() {
	a.shell = connection.New(connection.Config{
		AppBase: appBase(),
		OpenExternal: func(rawURL string) {
			runtime.BrowserOpenURL(a.ctx, rawURL)
		},
	})
}

// GetConnection reports the remembered connection choice (for the bundled UI's
// switcher).
func (a *App) GetConnection() connection.Info {
	return a.shell.Info()
}

// SetConnection remembers the connection choice and, when rawURL is not empty,
// the Holocron address. The bundled UI then reloads the window, which shows the
// connecting page in Holocron mode.
func (a *App) SetConnection(mode, rawURL string) (connection.Info, error) {
	info, err := a.shell.Set(mode, rawURL)
	if err == nil {
		runtime.MenuSetApplicationMenu(a.ctx, a.appMenu())
	}
	return info, err
}

// appMenu is the whole menu bar: one Connection menu, so the choice can be
// changed and a dropped connection retried from whichever page the window shows
// (the Holocron's page has no bridge to this app).
func (a *App) appMenu() *menu.Menu {
	mode := a.shell.Mode()
	m := menu.NewMenu()
	conn := m.AddSubmenu("Connection")
	conn.AddRadio("This computer", mode == connection.ModeLocal, nil, func(*menu.CallbackData) {
		a.switchTo(connection.ModeLocal)
	})
	conn.AddRadio("Holocron web UI", mode == connection.ModeHolocron, nil, func(*menu.CallbackData) {
		a.switchTo(connection.ModeHolocron)
	})
	conn.AddSeparator()
	conn.AddText("Reload / reconnect", keys.CmdOrCtrl("r"), func(*menu.CallbackData) {
		runtime.WindowReloadApp(a.ctx)
	})
	return m
}

func (a *App) switchTo(mode string) {
	if _, err := a.shell.Set(mode, ""); err != nil {
		_, _ = runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
			Type:    runtime.ErrorDialog,
			Title:   "gameshell-deploy",
			Message: "Could not remember the connection choice: " + err.Error(),
		})
		return
	}
	runtime.MenuSetApplicationMenu(a.ctx, a.appMenu())
	runtime.WindowReloadApp(a.ctx)
}

// domReady runs after every page load in the window. When the page is the
// Holocron's it installs the link guard, and re-checks that the Holocron really
// answers: a load that failed leaves the browser's own error page, which has no
// way back, so the window is sent to the connecting page instead (it retries).
func (a *App) domReady(ctx context.Context) {
	if !a.shell.RemoteActive() {
		return
	}
	runtime.WindowExecJS(ctx, a.shell.GuardScript())
	go func() {
		if a.shell.CheckRemote(ctx) {
			runtime.WindowReloadApp(ctx)
		}
	}()
}
