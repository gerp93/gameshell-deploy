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
		# Same name-resolution loop as create.sh: substring first, exact
		# name if more than one DigitalOcean key matches. create.sh uses
		# the resulting ID to attach the public key to the droplet;
		# delete.sh uses it to pin ssh/scp to the matching local identity
		# so a second similarly-named key in the agent cannot steal the
		# connection (or exhaust MaxAuthTries before the right one is
		# tried). Loops only when SSH_KEY_NAME_FLAG is unset — --ssh-key
		# is how the GUI drives this, and a retry loop there would hang
		# waiting on stdin that never comes.
		while true; do
			if [[ -n "$SSH_KEY_NAME_FLAG" ]]; then
				SSH_KEY_NAME="$SSH_KEY_NAME_FLAG"
				echo "SSH Key Name: $SSH_KEY_NAME (from --ssh-key)"
			else
				echo "Which of the following SSH Keys was attached to the database droplet?"
				echo "(Only keys that also exist on this computer — ~/.ssh or ssh-agent — are listed.)"
				LOCAL_DO_KEYS=$("$OPS_DIR/create.sh" --list-ssh-keys)
				if [[ -z "$LOCAL_DO_KEYS" ]]; then
					echo "No DigitalOcean SSH keys match a key on this machine."
					echo "Add this PC's public key to the droplet (and the DigitalOcean account), or skip the backup to tear down without SSH."
					exit 1
				fi
				printf '%s\n' "$LOCAL_DO_KEYS"
				read -p "SSH Key Name: " SSH_KEY_NAME
			fi
			if [[ -z "$SSH_KEY_NAME" ]]; then
				echo "SSH Key Name not provided"
				exit 1
			fi

			# grep -c exits 1 (a "failure" under set -e) when it counts zero
			# matches, even though it prints "0" correctly — every grep -c
			# here is `|| true`'d so a zero count is reported, not treated
			# as a script-aborting error.
			SSH_KEY_MATCHES=$(doctl compute ssh-key list --format=ID,Name --no-header | grep "$SSH_KEY_NAME" || true)
			SSH_KEY_MATCH_COUNT=$(printf '%s\n' "$SSH_KEY_MATCHES" | grep -c '.' || true)
			if [[ "$SSH_KEY_MATCH_COUNT" -eq 0 ]]; then
				echo "SSH Key ID not found"
				[[ -n "$SSH_KEY_NAME_FLAG" ]] && exit 1
				continue
			elif [[ "$SSH_KEY_MATCH_COUNT" -eq 1 ]]; then
				SSH_KEY_ID=$(printf '%s\n' "$SSH_KEY_MATCHES" | cut -d ' ' -f 1)
				SSH_KEY_RESOLVED_NAME=$(printf '%s\n' "$SSH_KEY_MATCHES" | awk '{print $2}')
				break
			fi

			# SSH_KEY_NAME matched more than one key as a substring (e.g.
			# "foo" also matching "foo-bar") — only proceed if exactly one
			# match is the exact name typed. Otherwise we'd pick an
			# arbitrary ID (or mash several together) and pin ssh to the
			# wrong local identity.
			SSH_KEY_EXACT=$(printf '%s\n' "$SSH_KEY_MATCHES" | awk -v name="$SSH_KEY_NAME" '$2 == name')
			SSH_KEY_EXACT_COUNT=$(printf '%s\n' "$SSH_KEY_EXACT" | grep -c '.' || true)
			if [[ "$SSH_KEY_EXACT_COUNT" -eq 1 ]]; then
				SSH_KEY_ID=$(printf '%s\n' "$SSH_KEY_EXACT" | cut -d ' ' -f 1)
				SSH_KEY_RESOLVED_NAME=$(printf '%s\n' "$SSH_KEY_EXACT" | awk '{print $2}')
				break
			fi

			echo "\"$SSH_KEY_NAME\" matches more than one SSH key:"
			printf '%s\n' "$SSH_KEY_MATCHES"
			if [[ -n "$SSH_KEY_NAME_FLAG" ]]; then
				echo "Be more specific with --ssh-key."
				exit 1
			fi
			echo "Type one of the names above exactly."
		done

		if ! "$OPS_DIR/create.sh" --list-ssh-keys | grep -qxF "$SSH_KEY_RESOLVED_NAME"; then
			echo "DigitalOcean SSH key \"$SSH_KEY_RESOLVED_NAME\" is not on this machine (no matching ~/.ssh/*.pub or ssh-agent identity)."
			echo "Copy the private key here, or skip the backup to tear down without SSH."
			exit 1
		fi

		# Pin ssh/scp to the local identity that matches this DigitalOcean
		# public key. ssh will otherwise try every key in the agent; with
		# two similar names that can exhaust MaxAuthTries before the one
		# actually on the droplet is offered. Prefer a matching ~/.ssh
		# private key; if the private key is only in the agent, a tempfile
		# of the public key is enough for OpenSSH to select it.
		SSH_KEY_PUB=$(doctl compute ssh-key get "$SSH_KEY_ID" --format=PublicKey --no-header)
		SSH_KEY_BLOB=$(printf '%s\n' "$SSH_KEY_PUB" | awk '{print $2}')
		if [[ -z "$SSH_KEY_BLOB" ]]; then
			echo "Could not read public key for SSH key ID $SSH_KEY_ID"
			exit 1
		fi
		SSH_IDENTITY=""
		for pub in "$HOME"/.ssh/*.pub; do
			[[ -f "$pub" ]] || continue
			if [[ "$(awk '{print $2}' "$pub")" == "$SSH_KEY_BLOB" ]]; then
				ident="${pub%.pub}"
				if [[ -f "$ident" ]]; then
					SSH_IDENTITY="$ident"
					break
				fi
			fi
		done
		if [[ -z "$SSH_IDENTITY" ]]; then
			SSH_IDENTITY_TEMP=$(mktemp)
			printf '%s\n' "$SSH_KEY_PUB" > "$SSH_IDENTITY_TEMP"
			chmod 600 "$SSH_IDENTITY_TEMP"
			SSH_IDENTITY="$SSH_IDENTITY_TEMP"
		fi
		echo "Using SSH identity $SSH_IDENTITY"

		echo "----------------------------------------"
		echo "Backing Up Database..."

		BACKUP_SQL_PATH="$BACKUP_DIR/$(date +%Y%m%d%H%M%S)_backup_${APP_NAME}.sql"

		DROPLET_IP=$(doctl compute droplet list --format=PublicIPv4,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
		if [[ -z "$DROPLET_IP" ]]; then
			echo "Droplet IP not found"
			exit 1
		fi

		# BatchMode so a missing key fails immediately instead of hanging
		# on a password prompt the GUI has no TTY to answer. IdentitiesOnly
		# so ssh-agent cannot offer a different similarly-named key first.
		SSH_OPTS=(
			-o BatchMode=yes
			-o StrictHostKeyChecking=no
			-o IdentitiesOnly=yes
			-i "$SSH_IDENTITY"
		)
		set +e
		ssh "${SSH_OPTS[@]}" root@"$DROPLET_IP" "mariadb-dump --order-by-primary $DB_NAME | sed -e 's/DEFINER[ ]*=[ ]*[^*]*\*/\*/' > /root/backup.sql"
		SSH_STATUS=$?
		set -e
		if [ "$SSH_STATUS" -ne 0 ]; then
			echo "SSH to root@$DROPLET_IP failed (exit $SSH_STATUS) with DigitalOcean key \"$SSH_KEY_NAME\"."
			echo "Use the same SSH key that was attached when the droplet was created."
			echo "If this droplet was created with an ambiguous/mangled SSH key name, it may have no usable key attached — skip the backup to tear it down."
			exit 1
		fi
		scp "${SSH_OPTS[@]}" root@"$DROPLET_IP":/root/backup.sql "$BACKUP_SQL_PATH" >/dev/null 2>&1

		if [ ! -f "$BACKUP_SQL_PATH" ]; then
			echo "Backup failed: backup file not found"
			exit 1
		fi

		if [ ! -s "$BACKUP_SQL_PATH" ]; then
			echo "Backup failed: backup file is empty"
			exit 1
		fi

		if find "$BACKUP_SQL_PATH" -mmin +1 -print -quit | grep -q .; then
			echo "Backup failed: backup file is older than 1 minute"
			exit 1
		fi

		BACKUP_SQL_SIZE=$(stat -c%s "$BACKUP_SQL_PATH")
		if (( BACKUP_SQL_SIZE < 1024 )); then
			echo "Backup failed: backup file is too small"
			exit 1
		fi

		BACKUP_SQL_LAST_LINE=$(tail -n 1 "$BACKUP_SQL_PATH")
		if ! [[ "$BACKUP_SQL_LAST_LINE" =~ ^"-- Dump completed on " ]]; then
			echo "Backup failed: backup file does not appear to be valid"
			exit 1
		fi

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
