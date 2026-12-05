#!/usr/bin/env bash
################################################################################
# Create a Digital Ocean instance of a gameshell-framework game.
#
# Usage:  ./create.sh APP_NAME [--ssh-key=NAME] [--tier=1|2|3] [--region=SLUG] [--target=TARGET] [--yes]
#         ./create.sh APP_NAME --list-tiers [--region=SLUG]
#         ./create.sh APP_NAME --list-regions
#         ./create.sh --list-ssh-keys
#   APP_NAME is the game name (e.g., timeline-trivia, card-judge). Config and
#   backups are read from games/APP_NAME/ relative to this script (or from
#   $GAMESHELL_DEPLOY_GAMES_DIR/APP_NAME/ when that is set, as the web UI does) — deploy.conf
#   (see deploy.conf.template) and, optionally, a backups/ directory of
#   GPG-encrypted database backups (*.sql.gpg); the newest is restored, and
#   without one the game starts with a fresh, empty database.
#
#   The branch deployed comes from deploy.conf's GIT_BRANCH; left blank, the
#   repo's own default branch is detected and used.
#
#   --ssh-key=NAME  skip the SSH key prompt, use this key name
#   --tier=1|2|3    skip the price tier prompt, use this tier. The number
#                   always refers to the same tier (1=xs/2=s/3=m) regardless
#                   of region availability — see --list-tiers below.
#   --region=SLUG   deploy to this region instead of deploy.conf's
#                   DROPLET_REGION, without editing the tracked config. Also
#                   applies to --list-tiers, so a caller can check tiers for
#                   a region before committing to it.
#   --target=TARGET deploy to digitalocean or holocron instead of deploy.conf's
#                   TARGET, for this run only — like --region, the tracked
#                   config is never rewritten. The chosen target's own
#                   deploy.conf values still apply (HOLOCRON_HOST_PORT is
#                   required for holocron). delete.sh/redeploy.sh/funnel.sh
#                   don't take it: they follow deploy.conf's TARGET.
#   --yes           auto-confirm the fork-sync push prompt
#   These flags exist so GUI wrappers can drive this script non-interactively;
#   omit any of them and the matching prompt below still runs as normal.
#
#   --list-tiers    print the tiers available in this game's configured
#                   region (one per line: NUMBER\tSLUG\tAPP_SIZE\tLABEL) and
#                   exit before touching secrets, backups, or the network
#                   beyond the availability check itself. Doesn't deploy
#                   anything — this is the same availability check the
#                   interactive/--tier paths run below, exposed standalone so
#                   a GUI can populate a tier dropdown without duplicating
#                   this logic in another language. NUMBER is stable and is
#                   exactly what --tier= above expects back.
#   --list-regions  print the regions offering at least one of these tiers
#                   (one per line: SLUG\tNAME) and exit, same query-only
#                   contract as --list-tiers. This is the same list the
#                   interactive retry prompt below offers when the configured
#                   region has no tiers available.
#   --list-ssh-keys print DigitalOcean SSH key names that also exist on this
#                   machine (matching ~/.ssh/*.pub or ssh-agent) and exit.
#                   No APP_NAME needed — this is the list the GUI dropdowns
#                   and the interactive SSH key prompt use, so a key that
#                   is only on another PC cannot be selected here.
#
# Operator secrets come from the environment (game-agnostic):
#   DEPLOY_SQL_USER      database user to create on the droplet
#   DEPLOY_SQL_PASSWORD  password for that user
#   GPG_PASSPHRASE       optional; decrypts the backup non-interactively
#                        (--batch --passphrase-fd) instead of prompting via
#                        pinentry. Needed when driven from the GUI, which has
#                        no TTY for pinentry to use; omit it for normal
#                        interactive CLI use and gpg prompts as usual.
#
# Extra per-game secrets (API keys, etc.) are listed by NAME only in
# deploy.conf's EXTRA_ENV_VARS. CLI use reads the values from the
# environment at create time (same as DEPLOY_SQL_*). The GUI writes those
# values into EXTRA_ENV_YAML_FILE (a 0600 tempfile in the same YAML shape
# as the SQL envs in templates/spec.yaml) so they don't have to survive a
# WSL `env KEY=VAL` argv hop — that's how SQL always landed and extra keys
# sometimes didn't. A leading '+' concatenates ENV_VAR_PREFIX
# ("+YT_API_KEY" with prefix TRACK_TIMELINE becomes
# TRACK_TIMELINE_YT_API_KEY); unmarked names are injected as-is. Commas
# are treated as separators, same as spaces.
################################################################################

set -e # exit on any command error

OPS_DIR="$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=lib/common.sh
source "$OPS_DIR/lib/common.sh"

# shellcheck source=lib/git.sh
source "$OPS_DIR/lib/git.sh"

################################################################################
# parse args

SSH_KEY_NAME_FLAG=""
PRICE_TIER_FLAG=""
REGION_FLAG=""
TARGET_FLAG=""
AUTO_YES=0
LIST_TIERS=0
LIST_REGIONS=0
LIST_SSH_KEYS=0
APP_NAME_ARG=""
for arg in "$@"; do
	case "$arg" in
		--ssh-key=*) SSH_KEY_NAME_FLAG="${arg#*=}" ;;
		--tier=*) PRICE_TIER_FLAG="${arg#*=}" ;;
		--region=*) REGION_FLAG="${arg#*=}" ;;
		--target=*) TARGET_FLAG="${arg#*=}" ;;
		--yes) AUTO_YES=1 ;;
		--list-tiers) LIST_TIERS=1 ;;
		--list-regions) LIST_REGIONS=1 ;;
		--list-ssh-keys) LIST_SSH_KEYS=1 ;;
		-*)
			echo "Unknown option: $arg"
			exit 1
			;;
		*) APP_NAME_ARG="$arg" ;;
	esac
done

# --list-ssh-keys is account+local, not per-game: it must run before the
# APP_NAME/deploy.conf checks so the GUI can fill the dropdown on startup
# without a game selected.
if [ "$LIST_SSH_KEYS" -eq 1 ]; then
	# shellcheck source=targets/digitalocean.sh
	source "$OPS_DIR/targets/digitalocean.sh"
	print_local_do_ssh_keys
	exit 0
fi

: "${APP_NAME_ARG:?Usage: ./create.sh APP_NAME [--ssh-key=NAME] [--tier=1|2|3] [--region=SLUG] [--target=TARGET] [--yes] [--list-tiers] [--list-regions]}"
# games/ normally sits beside this script; GAMESHELL_DEPLOY_GAMES_DIR (set by the
# web UI) moves it, so per-game state can live apart from the install.
GAMES_DIR="${GAMESHELL_DEPLOY_GAMES_DIR:-$OPS_DIR/games}"
GAME_CONFIG_DIR="$GAMES_DIR/$APP_NAME_ARG"

################################################################################
# allowed apps
#
# Refuse any app not on the allowed-apps list before anything else happens (before
# deploy.conf is sourced, which runs it as shell code). See templates/allowlist.sh.

# shellcheck source=templates/allowlist.sh
source "$OPS_DIR/templates/allowlist.sh"
gsd_require_allowed_app "$APP_NAME_ARG"

# Both --list-* flags are query-only: they print and exit without deploying,
# so everything below that exists to protect a real deploy (the staleness
# checks, secret validation) is skipped for them.
QUERY_ONLY=0
if [ "$LIST_TIERS" -eq 1 ] || [ "$LIST_REGIONS" -eq 1 ]; then
	QUERY_ONLY=1
fi

################################################################################
# check for new commits on this checkout's remote (never pulls automatically)
#
# This is gameshell-deploy's own git history, not the game's — bug fixes and
# behavior changes land here too, so a stale checkout can run with outdated
# logic. Only warns and confirms; never fetches destructively or merges.
# Skipped for the --list-* query modes: a GUI may call those repeatedly (e.g.
# every time the operator changes the region) and they don't need a network
# round-trip and a possible interactive prompt just to answer a question.

if [ "$QUERY_ONLY" -eq 1 ]; then
	: # skip, see comment above
else
	gsd_check_checkout_freshness
fi

################################################################################
# load per-game config

gsd_load_config

: "${APP_NAME:?deploy.conf must set APP_NAME}"
gsd_require_allowed_app "$APP_NAME"
: "${ENV_VAR_PREFIX:?deploy.conf must set ENV_VAR_PREFIX}"
: "${DB_NAME:?deploy.conf must set DB_NAME}"
: "${HTTP_PORT:?deploy.conf must set HTTP_PORT}"
: "${GIT_REPO:?deploy.conf must set GIT_REPO}"

################################################################################
# deploy target
#
# TARGET in deploy.conf picks where the game runs: "digitalocean" (the default,
# targets/digitalocean.sh) or "holocron" (the home server, targets/holocron.sh).
# Each target file defines one function per script, called here; this script only
# parses its arguments, checks the allowed-apps list and loads deploy.conf.

TARGET="${TARGET:-digitalocean}"
# --target overrides deploy.conf for this run only, same as --region below: the
# tracked config is never rewritten, so a one-off deploy elsewhere doesn't
# silently become the game's permanent target.
if [[ -n "$TARGET_FLAG" ]]; then
	TARGET="$TARGET_FLAG"
fi
# A game that is recorded as deployed to the other target must be torn down
# there first, or delete/redeploy would lose track of one of the two copies.
if [ "$QUERY_ONLY" -eq 0 ]; then
	RECORDED_TARGET=$(gsd_read_deployment)
	if [[ -n "$RECORDED_TARGET" && "$RECORDED_TARGET" != "$TARGET" ]]; then
		echo "$APP_NAME is already deployed to $RECORDED_TARGET (recorded in $GAME_CONFIG_DIR/deployed-to), not $TARGET."
		echo "Tear it down there first (./delete.sh $APP_NAME_ARG), or delete that file if the record is wrong."
		exit 1
	fi
fi
if [[ "$TARGET" == "holocron" ]]; then
	# shellcheck source=targets/holocron.sh
	source "$OPS_DIR/targets/holocron.sh"
	holocron_create
elif [[ "$TARGET" == "digitalocean" ]]; then
	# shellcheck source=targets/digitalocean.sh
	source "$OPS_DIR/targets/digitalocean.sh"
	digitalocean_create
else
	echo "Unknown TARGET: $TARGET (use digitalocean or holocron; set it in $CONFIG_PATH or pass --target)"
	exit 1
fi
