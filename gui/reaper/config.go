// Package reaper deletes DigitalOcean droplets that have been up too long, plus
// the volumes and reserved IPs that were attached to them. It exists because
// the games this tool deploys are throwaway: nothing in the account should live
// past a few hours, and a forgotten droplet keeps billing.
//
// IT DESTROYS DATA. A game deployed by create.sh has its MariaDB on the
// `<app>-database` droplet itself, so reaping that droplet destroys the game's
// database. The reaper takes no backup (delete.sh does; the reaper is not
// delete.sh). That is accepted by the operator, which is why it never defaults
// to deleting: the default mode is Report, which only lists what it would do.
//
// The reaper runs only in the headless web server (cmd/web); the desktop app
// never constructs one.
package reaper

import (
	"fmt"
	"strings"
	"time"
)

// Environment variables read by ConfigFromEnv.
const (
	EnvMode     = "GAMESHELL_DEPLOY_REAPER"
	EnvInterval = "GAMESHELL_DEPLOY_REAPER_INTERVAL"
	EnvMaxAge   = "GAMESHELL_DEPLOY_REAPER_MAX_AGE"
	// EnvToken is the variable doctl reads its API token from. The reaper checks
	// that it is set and uses the value only to blank it out of error text; it is
	// never logged, put in argv or shown in the UI.
	EnvToken = "DIGITALOCEAN_ACCESS_TOKEN"
)

// Defaults and lower bounds. A value under a bound is treated as a typo and
// replaced by the default, never clamped to the bound: "5" or "30s" must not
// turn into a reaper that kills everything older than half an hour.
const (
	DefaultInterval = 15 * time.Minute
	DefaultMaxAge   = 3 * time.Hour
	MinInterval     = 5 * time.Minute
	MinMaxAge       = 30 * time.Minute
	// MaxDropletsPerPass is the most droplets one pass will delete. If more
	// match, it deletes none: that many at once means something is wrong.
	MaxDropletsPerPass = 10
)

// Mode is what a pass does with what it finds.
type Mode string

const (
	// ModeOff runs no passes.
	ModeOff Mode = "off"
	// ModeReport lists what would be deleted and deletes nothing. The default.
	ModeReport Mode = "report"
	// ModeDelete really deletes. Only ever selected by setting it explicitly.
	ModeDelete Mode = "delete"
)

// Config is the reaper's settings.
type Config struct {
	Mode     Mode
	Interval time.Duration
	MaxAge   time.Duration
}

// ConfigFromEnv reads the three settings through lookup (os.Getenv in
// production). Anything unset, unknown or out of range falls back to the safe
// default (report mode, 15m, 3h); each fallback adds a warning for the log.
func ConfigFromEnv(lookup func(string) string) (Config, []string) {
	cfg := Config{Mode: ModeReport, Interval: DefaultInterval, MaxAge: DefaultMaxAge}
	var warnings []string

	switch raw := strings.TrimSpace(lookup(EnvMode)); strings.ToLower(raw) {
	case "":
		// Unset: report.
	case "off":
		cfg.Mode = ModeOff
	case "report":
		cfg.Mode = ModeReport
	case "delete":
		cfg.Mode = ModeDelete
	default:
		warnings = append(warnings, fmt.Sprintf("%s=%q is not off, report or delete; using report", EnvMode, raw))
	}

	cfg.Interval = durationEnv(lookup, EnvInterval, DefaultInterval, MinInterval, &warnings)
	cfg.MaxAge = durationEnv(lookup, EnvMaxAge, DefaultMaxAge, MinMaxAge, &warnings)
	return cfg, warnings
}

func durationEnv(lookup func(string) string, name string, def, min time.Duration, warnings *[]string) time.Duration {
	raw := strings.TrimSpace(lookup(name))
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		*warnings = append(*warnings, fmt.Sprintf("%s=%q is not a duration like 15m or 3h; using %s", name, raw, def))
		return def
	}
	if d < min {
		*warnings = append(*warnings, fmt.Sprintf("%s=%s is under the minimum of %s; using %s", name, d, min, def))
		return def
	}
	return d
}
