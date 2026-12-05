#!/usr/bin/env bash
################################################################################
# Back up and delete a Digital Ocean instance of a gameshell-framework game.
#
# Usage:  ./delete.sh APP_NAME [--backup=yes|no] [--ssh-key=NAME]
#   APP_NAME is the game name (e.g., timeline-trivia, card-judge). Config is
#   read from games/APP_NAME/deploy.conf. A new GPG-encrypted backup is
#   written into games/APP_NAME/backups before teardown (unless declined).
#
#   --backup=yes|no  skip the backup prompt, use this answer
#   --ssh-key=NAME   skip the SSH key prompt, use this key name for the
#                    backup ssh/scp. Same name resolution as create.sh
#                    (substring match, exact name if more than one hits).
#                    Ignored when not backing up — skip-backup teardown
#                    never SSHes, so a leftover droplet with no usable
#                    key can still be destroyed.
#   These flags exist so GUI wrappers can drive this script non-interactively;
#   omit them and the matching prompts below still run as normal.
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
# check for new commits on this checkout's remote (never pulls automatically)
#
# This is gameshell-deploy's own git history, not the game's — bug fixes and
# behavior changes land here too, so a stale checkout can run with outdated
# logic. Only warns and confirms; never fetches destructively or merges.

gsd_check_checkout_freshness

################################################################################
# parse args

BACKUP_FLAG=""
SSH_KEY_NAME_FLAG=""
APP_NAME_ARG=""
for arg in "$@"; do
	case "$arg" in
		--backup=*) BACKUP_FLAG="${arg#*=}" ;;
		--ssh-key=*) SSH_KEY_NAME_FLAG="${arg#*=}" ;;
		-*)
			echo "Unknown option: $arg"
			exit 1
			;;
		*) APP_NAME_ARG="$arg" ;;
	esac
done
: "${APP_NAME_ARG:?Usage: ./delete.sh APP_NAME [--backup=yes|no] [--ssh-key=NAME]}"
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

################################################################################
# deploy target
#
# TARGET in deploy.conf picks where the game runs: "digitalocean" (the default,
# everything below) or "holocron" (the home server, see targets/holocron.sh).
# Left unset, nothing below this block changes.

TARGET="${TARGET:-digitalocean}"
if [[ "$TARGET" == "holocron" ]]; then
	# shellcheck source=targets/holocron.sh
	source "$OPS_DIR/targets/holocron.sh"
	holocron_delete
elif [[ "$TARGET" != "digitalocean" ]]; then
	echo "Unknown TARGET in $CONFIG_PATH: $TARGET (use digitalocean or holocron)"
	exit 1
fi

DROPLET_NAME="$APP_NAME-database"
BACKUP_DIR="$GAME_CONFIG_DIR/backups"
SSH_IDENTITY_TEMP=""
trap '[[ -n "$SSH_IDENTITY_TEMP" ]] && rm -f "$SSH_IDENTITY_TEMP"' EXIT

################################################################################
# delete droplet

echo "----------------------------------------"
echo "Deleting Droplet..."

DROPLET_ID=$(doctl compute droplet list --format=ID,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
if [[ -z "$DROPLET_ID" ]]; then
	echo "Droplet ID not found"
else
	if [[ -n "$BACKUP_FLAG" ]]; then
		BACKUP_DB=$( [[ "$BACKUP_FLAG" == "no" ]] && echo "n" || echo "y" )
		echo "Backup database? $BACKUP_DB (from --backup)"
	else
		read -p "Do you want to backup the database? [Y/n]: " BACKUP_DB
	fi
	if [[ "$BACKUP_DB" != "n" ]]; then
		echo "----------------------------------------"
		gsd_do_resolve_ssh_identity "skip the backup to tear down without SSH"

		echo "----------------------------------------"
		echo "Backing Up Database..."

		BACKUP_SQL_PATH="$BACKUP_DIR/$(date +%Y%m%d%H%M%S)_backup_${APP_NAME}.sql"

		DROPLET_IP=$(doctl compute droplet list --format=PublicIPv4,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
		if [[ -z "$DROPLET_IP" ]]; then
			echo "Droplet IP not found"
			exit 1
		fi

		gsd_do_fetch_dump "$DROPLET_IP" "" "If this droplet was created with an ambiguous/mangled SSH key name, it may have no usable key attached — skip the backup to tear it down."

		gsd_validate_dump "$BACKUP_SQL_PATH"

		BACKUP_GPG_PATH="$BACKUP_SQL_PATH".gpg
		rm -f "$BACKUP_GPG_PATH"
		gsd_gpg_encrypt "$BACKUP_GPG_PATH" "$BACKUP_SQL_PATH"

		if [ ! -f "$BACKUP_GPG_PATH" ]; then
			echo "File not found: $BACKUP_GPG_PATH"
			exit 1
		fi

		echo "Database Backed Up"
	fi
	doctl compute droplet delete "$DROPLET_ID" --force
	echo "Droplet Deleted"
fi

################################################################################
# delete app

echo "----------------------------------------"
echo "Deleting App..."

APP_ID=$(doctl apps list --format=ID,Spec.Name --no-header | grep "$APP_NAME" | cut -d ' ' -f 1)
if [[ -z "$APP_ID" ]]; then
	echo "App ID not found"
else
	doctl apps delete "$APP_ID" --force
	echo "App Deleted"
fi

################################################################################

exit 0
