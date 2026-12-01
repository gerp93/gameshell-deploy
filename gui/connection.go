package main

// The desktop window's connection scope: this computer (the bundled UI) or one
// of the saved servers' hosted web UIs. The logic lives in package connection;
// this file is the Wails wiring (menu, window title, the bound methods the
// bundled UI calls).
//
// The window always shows the bundled UI. Its header has the scope bar
// ([ This computer | server | … ], frontend/src/connectionSwitcher.ts), the same
// component in the same place in every scope. While a deploy server is saved,
// "This computer" is left out of it unless the fallback setting is on. On this computer, the rest of the
// page is the deploy tool. For a deploy server the rest of the page is the
// server's own web UI in a frame (frontend/src/remoteApp.ts), so the bar belongs
// to this app and nothing is injected into the server's page. The frame has no
// bridge to this app: Wails drops bridge messages from any origin but its own,
// so the server's page can call none of the Go methods bound here.
//
// The native menu, Ctrl+Shift+L (a menu accelerator the window handles itself)
// and the window title are extras on top of the bar, and the --local start option
// is the last resort (see package connection's native.go).

import (
	"context"
	goruntime "runtime"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"gameshell-deploy-gui/connection"
)

// appBase is the app's own origin as the webview sees it (the start URL Wails
// uses): the origin a deploy server must allow as a frame ancestor.
func appBase() string {
	if goruntime.GOOS == "windows" {
		return "http://wails.localhost"
	}
	return "wails://wails"
}

func (a *App) initConnection() {
	a.shell = connection.New(connection.Config{AppBase: appBase()})
}

// GetConnection reports the active scope and the saved servers (for the scope bar).
func (a *App) GetConnection() connection.Info {
	return a.shell.Info()
}

// changed rebuilds the menu and title after a bound method changed the scope or
// servers. The bundled UI then reloads the window, which shows the new scope.
func (a *App) changed(info connection.Info, err error) (connection.Info, error) {
	if err == nil {
		runtime.MenuSetApplicationMenu(a.ctx, a.appMenu())
		a.refreshTitle()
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

// RemoveServer forgets a saved server; if it was active the window moves to
// another saved server, or to this computer when none is left.
func (a *App) RemoveServer(id string) (connection.Info, error) {
	return a.changed(a.shell.RemoveServer(id))
}

// SetLocalFallback turns the "also allow deploying from this computer (fallback)"
// setting on or off. It only changes what the scope bar offers; the window moves
// when the bundled UI selects a scope afterwards.
func (a *App) SetLocalFallback(allow bool) (connection.Info, error) {
	return a.changed(a.shell.SetLocalFallback(allow))
}

// CheckServer asks whether the saved server id answers and allows the window to
// show it in a frame. The scope bar's page calls it when the scope is a server;
// it is the only time a server is contacted.
func (a *App) CheckServer(id string) connection.Result {
	return a.shell.Check(a.ctx, id)
}

// menuLabel keeps a server's name from being read as a menu accelerator ("&").
func menuLabel(name string) string {
	return strings.ReplaceAll(name, "&", "&&")
}

// homeShortcut is the native way back to this computer. A menu accelerator is
// handled by the window before the page (or the frame) sees the key, so it works
// whatever the window shows.
func homeShortcut() *keys.Accelerator { return keys.Combo("l", keys.CmdOrCtrlKey, keys.ShiftKey) }

// appMenu is the whole menu bar: a Deploy server menu listing this computer
// (Ctrl+Shift+L) and every saved server (the active one checked), and a Help menu
// that says how to get back. It repeats the scope bar; it is not the way to rely on.
func (a *App) appMenu() *menu.Menu {
	info := a.shell.Info()
	m := menu.NewMenu()
	conn := m.AddSubmenu("Deploy server")
	if info.LocalAllowed {
		conn.AddRadio(connection.LocalName, info.Local(), homeShortcut(), func(*menu.CallbackData) {
			a.switchTo(connection.ScopeLocal)
		})
	} else {
		// This computer is hidden while a deploy server is saved; the same
		// shortcut offers it as a fallback, so a server that is down never locks
		// the user out (the choice is asked for in a native dialog, which does not
		// depend on the page).
		conn.AddText("Use this computer as fallback…", homeShortcut(), func(*menu.CallbackData) {
			a.offerFallback()
		})
	}
	for _, sv := range info.Servers {
		id := sv.ID
		conn.AddRadio(menuLabel(sv.Name), info.Scope == id, nil, func(*menu.CallbackData) {
			a.switchTo(id)
		})
	}
	conn.AddSeparator()
	conn.AddText("Manage deploy servers…", nil, func(*menu.CallbackData) {
		// The scope bar's dialog, in whichever scope the window is.
		runtime.EventsEmit(a.ctx, "manage-servers")
	})
	conn.AddText("Reload / reconnect", keys.CmdOrCtrl("r"), func(*menu.CallbackData) {
		runtime.WindowReloadApp(a.ctx)
	})
	help := m.AddSubmenu("Help")
	help.AddText("Getting back…", nil, func(*menu.CallbackData) {
		_, _ = runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
			Type:    runtime.InfoDialog,
			Title:   "gameshell-deploy",
			Message: connection.BackHelp(a.shell.Info()),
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
		a.fallbackError(err)
		return
	}
	runtime.WindowReloadApp(a.ctx)
}

// offerFallback asks, in a native dialog, whether to use this computer as the
// fallback (turning the setting on) and, when confirmed, opens this computer.
func (a *App) offerFallback() {
	const yes = "Use this computer"
	choice, err := runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
		Type:          runtime.QuestionDialog,
		Title:         "gameshell-deploy",
		Message:       "Use this computer as a fallback?\n\nThe deploy server is the main place to deploy. Deploying from this computer uses the settings and backups saved on this computer, so they must match the deploy server's (for example synced with File Shuttle). This turns on \"" + connection.FallbackLabel + "\" in Deploy servers.",
		Buttons:       []string{yes, "Cancel"},
		DefaultButton: "Cancel",
		CancelButton:  "Cancel",
	})
	if err != nil || choice != yes {
		return
	}
	if _, err := a.changed(a.shell.SetLocalFallback(true)); err != nil {
		a.fallbackError(err)
		return
	}
	a.switchTo(connection.ScopeLocal)
}

func (a *App) fallbackError(err error) {
	_, _ = runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
		Type:    runtime.ErrorDialog,
		Title:   "gameshell-deploy",
		Message: "Could not remember the connection choice: " + err.Error(),
	})
}

// domReady runs after every page load in the window: it names the scope in the
// native title bar, which no page can cover.
func (a *App) domReady(ctx context.Context) {
	runtime.WindowSetTitle(ctx, connection.WindowTitle(a.shell.Info()))
}
