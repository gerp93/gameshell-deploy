#!/usr/bin/env bash
################################################################################
# Put a game running on the home server (TARGET=holocron) on the internet through
# Tailscale Funnel, take it off again, or show what Funnel serves right now.
#
# Usage:  ./funnel.sh APP_NAME on [--yes]
#         ./funnel.sh APP_NAME off
#         ./funnel.sh APP_NAME status
#         ./funnel.sh APP_NAME info      (one machine-readable line; the GUI uses it)
#   Funnel only allows ports 443, 8443 and 10000 on the box's .ts.net name, so
#   at most three games can be public, one each. deploy.conf's
#   HOLOCRON_FUNNEL_PORT says which port this game uses; the game itself stays
#   published on the box's own HOLOCRON_HOST_PORT and Funnel proxies to it.
#
#   create.sh never turns this on: a game is private until you run "on".
#   "on" asks for a yes first (--yes skips the question).
#
#   Before the first "on" two switches in the Tailscale admin console must be
#   on (they are account settings this tool never touches): DNS > HTTPS
#   Certificates, and the access policy must allow Funnel for the box (the
#   "funnel" node attribute). `tailscale funnel` prints a link when one is
#   missing.
################################################################################

set -e # exit on any command error

OPS_DIR="$(cd "$(dirname "$0")" && pwd)"

AUTO_YES=0
APP_NAME_ARG=""
ACTION=""
for arg in "$@"; do
	case "$arg" in
		--yes) AUTO_YES=1 ;;
		-*)
			echo "Unknown option: $arg"
			exit 1
			;;
		on | off | status | info) ACTION="$arg" ;;
		*) APP_NAME_ARG="$arg" ;;
	esac
done
: "${APP_NAME_ARG:?Usage: ./funnel.sh APP_NAME on|off|status|info [--yes]}"
: "${ACTION:?Usage: ./funnel.sh APP_NAME on|off|status|info [--yes]}"
# games/ normally sits beside this script; GAMESHELL_DEPLOY_GAMES_DIR (set by the
# web UI) moves it, so per-game state can live apart from the install.
GAMES_DIR="${GAMESHELL_DEPLOY_GAMES_DIR:-$OPS_DIR/games}"
GAME_CONFIG_DIR="$GAMES_DIR/$APP_NAME_ARG"

################################################################################
# allowed apps
#
# Refuse any app not on the allowed-apps list before anything else happens (before
# deploy.conf is sourced, which runs it as shell code). See templates/allowlist.sh.

# shellcheck source=lib/common.sh
source "$OPS_DIR/lib/common.sh"
# shellcheck source=templates/allowlist.sh
source "$OPS_DIR/templates/allowlist.sh"
gsd_require_allowed_app "$APP_NAME_ARG"

CONFIG_PATH="$GAME_CONFIG_DIR/deploy.conf"
if [ ! -f "$CONFIG_PATH" ]; then
	echo "Config not found: $CONFIG_PATH"
	exit 1
fi
# shellcheck disable=SC1090
source "$CONFIG_PATH"
: "${APP_NAME:?deploy.conf must set APP_NAME}"
gsd_require_allowed_app "$APP_NAME"

gsd_resolve_target
if [[ "$TARGET" != "holocron" ]]; then
	echo "$APP_NAME_ARG is not a holocron game (TARGET in $CONFIG_PATH, or its deployed-to record). Funnel only applies to the home server."
	exit 1
fi

# shellcheck source=targets/holocron.sh
source "$OPS_DIR/targets/holocron.sh"
if [[ "$ACTION" == "info" ]]; then
	holocron_info
else
	holocron_funnel "$ACTION"
fi
