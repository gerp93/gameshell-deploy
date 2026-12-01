package main

// The desktop window's connection scope: this computer (the bundled UI) or one
// of the saved servers' hosted web UIs. The logic lives in package connection;
// this file is the Wails wiring (menu, window navigation, the bound methods the
// bundled UI calls).
//
// While a server is the active scope the webview is navigated to that server's
// origin. Wails refuses bridge messages from any origin but its own, so that page
// can call none of the Go methods bound here. Wails v2 has no navigation or
// new-window hook, so links that leave the server are caught by a small script
// injected into the page (connection.GuardScript), which also adds the floating
// scope switcher; both talk to the shell's endpoints on the app's own origin.
//
// That injection depends on the server's page, so it is only the second way
// back. The first is native and works whatever the page does: the Deploy server
// menu (with "This computer" first), Ctrl+Shift+L (a menu accelerator the window
// handles itself, even while the page has the keyboard), the window title naming
// the server and the shortcut, a Help item that explains all of it, and starting
// the app with --local (see localFlag).

import (
	"context"
	"encoding/json"
	goruntime "runtime"
	"strings"
	"time"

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
		// The scope changed through the shell's own endpoints (the connecting
		// page, the injected switcher): the menu's check mark follows.
		OnChange: func() {
			if a.ctx != nil {
				runtime.MenuSetApplicationMenu(a.ctx, a.appMenu())
			}
		},
	})
}

// GetConnection reports the active scope and the saved servers (for the bundled
// UI's scope switcher).
func (a *App) GetConnection() connection.Info {
	return a.shell.Info()
}

// changed rebuilds the menu after a bound method changed the scope or servers.
// The bundled UI then reloads the window, which shows the new scope.
func (a *App) changed(info connection.Info, err error) (connection.Info, error) {
	if err == nil {
		runtime.MenuSetApplicationMenu(a.ctx, a.appMenu())
	}
	return info, err
}

// SelectScope makes "local" or a saved server's ID the active scope.
func (a *App) SelectScope(scope string) (connection.Info, error) {
	return a.changed(a.shell.Select(scope))
}

// AddServer saves a server (an empty name becomes its host name) and makes it
// the active scope.
func (a *App) AddServer(name, rawURL string) (connection.Info, error) {
	return a.changed(a.shell.AddServer(name, rawURL))
}

// UpdateServer renames a saved server and/or changes its address.
func (a *App) UpdateServer(id, name, rawURL string) (connection.Info, error) {
	return a.changed(a.shell.UpdateServer(id, name, rawURL))
}

// RemoveServer forgets a saved server; if it was active the scope becomes this
// computer.
func (a *App) RemoveServer(id string) (connection.Info, error) {
	return a.changed(a.shell.RemoveServer(id))
}

// menuLabel keeps a server's name from being read as a menu accelerator ("&").
func menuLabel(name string) string {
	return strings.ReplaceAll(name, "&", "&&")
}

// homeShortcut is the native way back to this computer. A menu accelerator is
// handled by the window before the page sees the key, so it works on any page.
func homeShortcut() *keys.Accelerator { return keys.Combo("l", keys.CmdOrCtrlKey, keys.ShiftKey) }

// appMenu is the whole menu bar: one Deploy server menu listing this computer
// (Ctrl+Shift+L) and every saved server (the active one checked), so the scope
// can be changed and a dropped connection retried from whichever page the window
// shows (a server's page has no bridge to this app), and a Help menu that says
// how to get back.
func (a *App) appMenu() *menu.Menu {
	info := a.shell.Info()
	m := menu.NewMenu()
	conn := m.AddSubmenu("Deploy server")
	conn.AddRadio(connection.LocalName, info.Local(), homeShortcut(), func(*menu.CallbackData) {
		a.switchTo(connection.ScopeLocal)
	})
	for _, sv := range info.Servers {
		id := sv.ID
		conn.AddRadio(menuLabel(sv.Name), info.Scope == id, nil, func(*menu.CallbackData) {
			a.switchTo(id)
		})
	}
	conn.AddSeparator()
	conn.AddText("Manage deploy servers…", nil, func(*menu.CallbackData) {
		a.manageServers()
	})
	conn.AddText("Reload / reconnect", keys.CmdOrCtrl("r"), func(*menu.CallbackData) {
		runtime.WindowReloadApp(a.ctx)
	})
	help := m.AddSubmenu("Help")
	help.AddText("Getting back to this computer…", nil, func(*menu.CallbackData) {
		_, _ = runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
			Type:    runtime.InfoDialog,
			Title:   "gameshell-deploy",
			Message: connection.BackHelp,
		})
	})
	return m
}

func (a *App) refreshTitle() {
	if a.ctx != nil {
		runtime.WindowSetTitle(a.ctx, connection.WindowTitle(a.shell.Info()))
	}
}

func (a *App) switchTo(scope string) {
	if _, err := a.changed(a.shell.Select(scope)); err != nil {
		_, _ = runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
			Type:    runtime.ErrorDialog,
			Title:   "gameshell-deploy",
			Message: "Could not remember the connection choice: " + err.Error(),
		})
		return
	}
	a.refreshTitle()
	runtime.WindowReloadApp(a.ctx)
}

// manageServers brings the window back to this computer with the Manage servers
// dialog open (the bundled UI opens it for the #manage-servers address). Works
// from a server's page too: the address is the app's own origin.
func (a *App) manageServers() {
	if _, err := a.changed(a.shell.Select(connection.ScopeLocal)); err != nil {
		return
	}
	a.refreshTitle()
	target, _ := json.Marshal(appBase() + "/#manage-servers")
	runtime.WindowExecJS(a.ctx, "window.location.href = "+string(target)+";")
}

// reinjectEvery is how often the guard script is run again in a server's page.
// The script is idempotent and only re-checks that the switcher is still there;
// this catches what the page's own events miss (a single-page app replacing its
// whole body without navigating, a navigation Wails does not report).
const reinjectEvery = 3 * time.Second

// domReady runs after every page load in the window. When the scope is a server
// it injects the link guard and the floating switcher (the script itself does
// nothing on a page that is not the server's, so it is safe to run on the
// connecting page too), names the scope in the title, and re-checks that the
// server really answers: a load that failed leaves the browser's own error page,
// which has no way back, so the window is sent to the connecting page instead
// (it retries).
func (a *App) domReady(ctx context.Context) {
	runtime.WindowSetTitle(ctx, connection.WindowTitle(a.shell.Info()))
	if _, ok := a.shell.Info().Active(); !ok {
		return
	}
	runtime.WindowExecJS(ctx, a.shell.GuardScript())
	if !a.shell.RemoteActive() {
		return
	}
	go func() {
		if a.shell.CheckRemote(ctx) {
			runtime.WindowReloadApp(ctx)
		}
	}()
}

// keepSwitcher re-runs the guard script every few seconds while the window is on
// a server's page, until the app shuts down (stop is closed).
func (a *App) keepSwitcher(ctx context.Context, stop <-chan struct{}) {
	t := time.NewTicker(reinjectEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if a.shell.RemoteActive() {
				runtime.WindowExecJS(ctx, a.shell.GuardScript())
			}
		}
	}
}
