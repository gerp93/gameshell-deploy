// Package paths says where a game's per-game state (games/APP_NAME/: its
// deploy.conf, backups/ and last-run logs) lives. By default that is the games/
// folder inside the gameshell-deploy checkout, exactly where create.sh and the
// other scripts look. The web mode (cmd/web) can move it elsewhere, so the
// scripts and templates can sit in a read-only install directory while the
// state lives under a separate data directory; it then also exports
// GAMESHELL_DEPLOY_GAMES_DIR, which the scripts honor.
package paths

import (
	"os"
	"path/filepath"
	"sync"
)

// GamesDirEnv is the environment variable the scripts read to find games/.
const GamesDirEnv = "GAMESHELL_DEPLOY_GAMES_DIR"

var (
	mu       sync.RWMutex
	override string
)

// SetGamesDir moves games/ to dir (and exports it for the scripts). An empty dir
// restores the default of opsDir/games. The desktop app never calls this.
func SetGamesDir(dir string) error {
	mu.Lock()
	defer mu.Unlock()
	override = dir
	if dir == "" {
		return os.Unsetenv(GamesDirEnv)
	}
	return os.Setenv(GamesDirEnv, dir)
}

// GamesDir is the folder holding one subfolder per game.
func GamesDir(opsDir string) string {
	mu.RLock()
	defer mu.RUnlock()
	if override != "" {
		return override
	}
	return filepath.Join(opsDir, "games")
}

// GameDir is games/appName.
func GameDir(opsDir, appName string) string {
	return filepath.Join(GamesDir(opsDir), appName)
}
