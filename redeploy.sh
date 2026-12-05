#!/usr/bin/env bash
################################################################################
# Redeploy the app code of an existing Digital Ocean instance of a
# gameshell-framework game, leaving the database droplet running.
#
# Usage:  ./redeploy.sh APP_NAME [--backup=yes|no] [--ssh-key=NAME] [--force-rebuild] [--yes]
#         ./redeploy.sh APP_NAME --check
#   APP_NAME is the game name (e.g., timeline-trivia, card-judge). Config is
#   read from games/APP_NAME/deploy.conf. The app and database droplet must
#   already exist (see create.sh); nothing is created or deleted — App
#   Platform just builds the latest commit of the branch and rolls it out.
#
#   The game applies its own schema migrations on startup (idempotent SQL,
#   re-run on every boot), so a live database is migrated in place. If the
#   new build fails to start, App Platform keeps serving the previous one.
#
#   Before deploying this script:
#     - syncs the fork with its upstream, if deploy.conf sets GIT_UPSTREAM
#     - warns if the commits about to ship add destructive SQL (DROP, DELETE,
#       UPDATE, TRUNCATE, MODIFY/CHANGE column) compared with what is deployed
#     - writes a fresh GPG-encrypted backup into games/APP_NAME/backups
#       (unless declined), which create.sh restores from next time
#
#   The app spec is NOT re-rendered: env vars (SQL host, extra API keys), the
#   app size, and the branch stay as create.sh set them. To change those,
#   tear down and create again.
#
#   --backup=yes|no   skip the backup prompt, use this answer
#   --ssh-key=NAME    skip the SSH key prompt, use this key name for the
#                     backup ssh/scp. Same name resolution as create.sh.
#                     Ignored when not backing up.
#   --force-rebuild   rebuild without reusing App Platform's build cache
#   --yes             auto-confirm the fork-sync push and the destructive-SQL
#                     warning prompts
#   These flags exist so GUI wrappers can drive this script non-interactively;
#   omit them and the matching prompts below still run as normal.
#
#   --check           read-only: report whether the branch has commits newer
#                     than what is deployed, then exit before any prompt,
#                     backup, or deployment. A GUI uses this to tell the
#                     operator there is new code to redeploy without
#                     duplicating this logic in another language. Prints one
#                     machine-readable line (tab-separated):
#                       REDEPLOY_CHECK STATE DEPLOYED LATEST COMMITS BRANCH NOTE
#                     STATE is current, behind, unknown, or no-app. COMMITS is
#                     the number of new commits (blank when it couldn't be
#                     counted); NOTE says why when STATE is unknown or the
#                     commits couldn't be compared. When behind, any
#                     destructive SQL those commits add follows, one
#                     "REDEPLOY_CHECK_SQL<TAB>file: line" per hit — the same
#                     lines the pre-deploy warning prints, so a GUI can show
#                     them before it passes --yes. Other output lines are
#                     progress noise; only lines with these prefixes count.
#
# Operator secret (optional): GPG_PASSPHRASE encrypts the new backup
# non-interactively (--batch --passphrase-fd) instead of prompting via
# pinentry. Needed when driven from the GUI, which has no TTY for pinentry
# to use; omit it for normal interactive CLI use and gpg prompts as usual.
################################################################################

set -e # exit on any command error

OPS_DIR="$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=lib/common.sh
source "$OPS_DIR/lib/common.sh"

# shellcheck source=lib/git.sh
source "$OPS_DIR/lib/git.sh"
# shellcheck source=lib/backup.sh
source "$OPS_DIR/lib/backup.sh"

# Refuse an app that is not on the allowed-apps list before anything else happens,
# even the remote checks below (the arguments are only parsed further down, so the
# app is picked out here the same way: the last non-option argument). The check
# runs again on the parsed name and on deploy.conf's APP_NAME. See templates/allowlist.sh.
# shellcheck source=templates/allowlist.sh
source "$OPS_DIR/templates/allowlist.sh"
ALLOW_EARLY_APP=""
for arg in "$@"; do
	case "$arg" in
		-*) ;;
		*) ALLOW_EARLY_APP="$arg" ;;
	esac
done
[[ -z "$ALLOW_EARLY_APP" ]] || gsd_require_allowed_app "$ALLOW_EARLY_APP"

################################################################################
# parse args

BACKUP_FLAG=""
SSH_KEY_NAME_FLAG=""
FORCE_REBUILD=0
AUTO_YES=0
CHECK_ONLY=0
APP_NAME_ARG=""
for arg in "$@"; do
	case "$arg" in
		--backup=*) BACKUP_FLAG="${arg#*=}" ;;
		--ssh-key=*) SSH_KEY_NAME_FLAG="${arg#*=}" ;;
		--force-rebuild) FORCE_REBUILD=1 ;;
		--yes) AUTO_YES=1 ;;
		--check) CHECK_ONLY=1 ;;
		-*)
			echo "Unknown option: $arg"
			exit 1
			;;
		*) APP_NAME_ARG="$arg" ;;
	esac
done
: "${APP_NAME_ARG:?Usage: ./redeploy.sh APP_NAME [--backup=yes|no] [--ssh-key=NAME] [--force-rebuild] [--yes] | --check}"
# games/ normally sits beside this script; GAMESHELL_DEPLOY_GAMES_DIR (set by the
# web UI) moves it, so per-game state can live apart from the install.
GAMES_DIR="${GAMESHELL_DEPLOY_GAMES_DIR:-$OPS_DIR/games}"
GAME_CONFIG_DIR="$GAMES_DIR/$APP_NAME_ARG"

################################################################################
# allowed apps
#
# Refuse any app not on the allowed-apps list before anything else happens (before
# deploy.conf is sourced, which runs it as shell code). See templates/allowlist.sh.

gsd_require_allowed_app "$APP_NAME_ARG"

################################################################################
# load per-game config

gsd_load_config

: "${APP_NAME:?deploy.conf must set APP_NAME}"
gsd_require_allowed_app "$APP_NAME"
: "${DB_NAME:?deploy.conf must set DB_NAME}"
: "${GIT_REPO:?deploy.conf must set GIT_REPO}"

################################################################################
# deploy target
#
# TARGET in deploy.conf picks where the game runs: "digitalocean" (the default,
# targets/digitalocean.sh) or "holocron" (the home server, targets/holocron.sh).
# Each target file defines one function per script, called here; this script only
# parses its arguments, checks the allowed-apps list and loads deploy.conf.

TARGET="${TARGET:-digitalocean}"
if [[ "$TARGET" == "holocron" ]]; then
	# shellcheck source=targets/holocron.sh
	source "$OPS_DIR/targets/holocron.sh"
	holocron_redeploy
elif [[ "$TARGET" == "digitalocean" ]]; then
	# shellcheck source=targets/digitalocean.sh
	source "$OPS_DIR/targets/digitalocean.sh"
	digitalocean_redeploy
else
	echo "Unknown TARGET in $CONFIG_PATH: $TARGET (use digitalocean or holocron)"
	exit 1
fi
