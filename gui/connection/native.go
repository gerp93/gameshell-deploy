package connection

import "strings"

// The way back to this computer is the scope bar the app draws at the top of its
// window, the same in every scope. These are the extra, native ways (the desktop
// shell wires them to the window, see the root package's connection.go): they do
// not depend on any page. The text lives here so it is tested with the rest and
// the README and the Help dialog cannot drift apart.

// HomeShortcutLabel is the keyboard shortcut that goes back to this computer.
// The window handles it itself, so it works whatever the page shows.
const HomeShortcutLabel = "Ctrl+Shift+L"

// LocalFlag is the command-line option that starts the app on this computer
// whatever was remembered: the last way back from a server's page.
const LocalFlag = "--local"

// BackHelp is the text of the Help menu's "Getting back to this computer…".
const BackHelp = `The bar at the top of the window is the same on this computer and on a deploy server: click "This computer" in it to go back.

Two more ways, in case that ever fails:

- Press ` + HomeShortcutLabel + `.
- Or open the "Deploy server" menu at the top of the window and choose "This computer".

And if the window cannot be used at all: close the app and start it with the ` + LocalFlag + ` option (for example from a shortcut whose target ends in " ` + LocalFlag + `"). It starts on this computer and remembers that.`

// WindowTitle is the native title bar's text, which no page can cover: on a
// deploy server it names the server and says how to get back.
func WindowTitle(info Info) string {
	if sv, ok := info.Active(); ok {
		return "gameshell-deploy — deploy server: " + sv.Name + " — " + HomeShortcutLabel + " = this computer"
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
