package connection

import "strings"

// The way back to this computer is the scope bar the app draws at the top of its
// window, the same in every scope. These are the extra, native ways (the desktop
// shell wires them to the window, see the root package's connection.go): they do
// not depend on any page. The text lives here so it is tested with the rest and
// the README and the Help dialog cannot drift apart.

// HomeShortcutLabel is the keyboard shortcut that goes back to this computer, or
// (while a deploy server hides it) offers to use it as the fallback. The window
// handles it itself, so it works whatever the page shows.
const HomeShortcutLabel = "Ctrl+Shift+L"

// LocalFlag is the command-line option that starts the app on this computer for
// that run whatever was remembered (and even while a deploy server hides it): the
// last way back from a server's page.
const LocalFlag = "--local"

// BackHelp is the text of the Help menu's "Getting back…". It depends on whether
// this computer is currently shown in the scope bar.
func BackHelp(info Info) string {
	if info.LocalAllowed {
		return `The bar at the top of the window is the same on this computer and on a deploy server: click "This computer" in it to go back.

Two more ways, in case that ever fails:

- Press ` + HomeShortcutLabel + `.
- Or open the "Deploy server" menu at the top of the window and choose "This computer".

And if the window cannot be used at all: close the app and start it with the ` + LocalFlag + ` option (for example from a shortcut whose target ends in " ` + LocalFlag + `"). It starts on this computer for that run.`
	}
	return `While a deploy server is saved, the deploy server is the main place to deploy and this computer is hidden: it is only a fallback.

If the deploy server is down and you need this computer:

- Click "Use this computer as fallback" on the page that says it can't reach the deploy server, or
- Press ` + HomeShortcutLabel + `, or open the "Deploy server" menu and choose "Use this computer as fallback…", or
- Open "Manage deploy servers" (the gear in the bar) and tick "` + FallbackLabel + `".

If the window cannot be used at all: close the app and start it with the ` + LocalFlag + ` option (for example from a shortcut whose target ends in " ` + LocalFlag + `"). It starts on this computer for that run.

Settings and backups on this computer and on the deploy server are separate. Keep them in step (for example with File Shuttle) before you deploy from this computer.`
}

// FallbackLabel is the text of the "Deploy servers" dialog's checkbox.
const FallbackLabel = "Also allow deploying from this computer (fallback)"

// WindowTitle is the native title bar's text, which no page can cover: on a
// deploy server it names the server and, when this computer can be chosen, says how
// to get back.
func WindowTitle(info Info) string {
	if sv, ok := info.Active(); ok {
		t := "gameshell-deploy — deploy server: " + sv.Name
		if info.LocalAllowed {
			t += " — " + HomeShortcutLabel + " = this computer"
		}
		return t
	}
	return "gameshell-deploy"
}

// WantsLocal reports whether the command-line arguments (without the program
// name) ask to start on this computer.
func WantsLocal(args []string) bool {
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case LocalFlag, "-local", "/local":
			return true
		}
	}
	return false
}
