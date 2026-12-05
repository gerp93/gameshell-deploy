#!/usr/bin/env bash
################################################################################
# Shared by create.sh, delete.sh and redeploy.sh: the steps that are the same
# whichever target a game runs on. Sourced, never run. Nothing here knows about
# a particular game or a particular target; per-game values come from
# deploy.conf, per-target steps live in targets/.
#
# Needs OPS_DIR (the folder holding the scripts) and, for gsd_load_config,
# GAME_CONFIG_DIR (games/APP_NAME) to be set by the caller.
################################################################################

################################################################################
# check for new commits on this checkout's remote (never pulls automatically)
#
# This is gameshell-deploy's own git history, not the game's — bug fixes and
# behavior changes land here too, so a stale checkout can run with outdated
# logic. Only warns and confirms; never fetches destructively or merges.

gsd_check_checkout_freshness() {
	local BEHIND_COUNT CONFIRM_STALE UPSTREAM_DEFAULT_BRANCH UPSTREAM_BEHIND_COUNT CONFIRM_UPSTREAM_STALE
	echo "----------------------------------------"
	if ! git -C "$OPS_DIR" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
		echo "Not a git checkout, skipping remote check."
	elif ! git -C "$OPS_DIR" fetch --quiet 2>/dev/null; then
		echo "Could not fetch origin (offline?), skipping remote check."
	elif ! git -C "$OPS_DIR" rev-parse --abbrev-ref --symbolic-full-name '@{u}' >/dev/null 2>&1; then
		echo "No upstream tracking branch configured for origin, skipping remote check."
	else
		BEHIND_COUNT=$(git -C "$OPS_DIR" rev-list --count 'HEAD..@{u}')
		if [ "$BEHIND_COUNT" -gt 0 ]; then
			echo "This gameshell-deploy checkout is $BEHIND_COUNT commit(s) behind its remote:"
			git -C "$OPS_DIR" log --oneline 'HEAD..@{u}'
			read -p "Continue anyway without updating? (y/N): " CONFIRM_STALE
			if ! [[ "$CONFIRM_STALE" =~ ^[Yy]$ ]]; then
				echo "Aborted. Run 'git pull' in $OPS_DIR to update, then try again."
				exit 1
			fi
		else
			echo "This gameshell-deploy checkout is up to date with its remote."
		fi
	fi

	# If this gameshell-deploy checkout is itself a GitHub fork (has a
	# conventional "upstream" remote), check that too — same fetch-only,
	# never-pull, confirm pattern, just against the original repo instead of
	# the fork. Unrelated to the game's own GIT_REPO/GIT_UPSTREAM fork-sync
	# below — that's about the game being deployed, this is about this tool.
	if ! git -C "$OPS_DIR" remote get-url upstream >/dev/null 2>&1; then
		echo "This gameshell-deploy checkout has no 'upstream' remote (not a fork), skipping upstream check."
	elif ! git -C "$OPS_DIR" fetch --quiet upstream 2>/dev/null; then
		echo "Could not fetch this gameshell-deploy checkout's upstream (offline?), skipping upstream check."
	else
		UPSTREAM_DEFAULT_BRANCH=$(git -C "$OPS_DIR" ls-remote --symref upstream HEAD | sed -n 's#^ref: refs/heads/\(.*\)\tHEAD$#\1#p')
		if [ -z "$UPSTREAM_DEFAULT_BRANCH" ]; then
			echo "Could not determine this gameshell-deploy checkout's upstream default branch, skipping upstream check."
		else
			UPSTREAM_BEHIND_COUNT=$(git -C "$OPS_DIR" rev-list --count "HEAD..upstream/$UPSTREAM_DEFAULT_BRANCH")
			if [ "$UPSTREAM_BEHIND_COUNT" -gt 0 ]; then
				echo "This gameshell-deploy checkout is $UPSTREAM_BEHIND_COUNT commit(s) behind its upstream/$UPSTREAM_DEFAULT_BRANCH:"
				git -C "$OPS_DIR" log --oneline "HEAD..upstream/$UPSTREAM_DEFAULT_BRANCH"
				read -p "Continue anyway without syncing? (y/N): " CONFIRM_UPSTREAM_STALE
				if ! [[ "$CONFIRM_UPSTREAM_STALE" =~ ^[Yy]$ ]]; then
					echo "Aborted. Sync this gameshell-deploy checkout with upstream/$UPSTREAM_DEFAULT_BRANCH, then try again."
					exit 1
				fi
			else
				echo "This gameshell-deploy checkout is up to date with its upstream/$UPSTREAM_DEFAULT_BRANCH."
			fi
		fi
	fi
}

################################################################################
# load per-game config
#
# Sets CONFIG_PATH and sources deploy.conf into the caller's shell. The
# required-value checks stay in each script: they differ per script.

gsd_load_config() {
	CONFIG_PATH="$GAME_CONFIG_DIR/deploy.conf"
	if [ ! -f "$CONFIG_PATH" ]; then
		echo "Config not found: $CONFIG_PATH"
		exit 1
	fi
	# Unquoted EXTRA_ENV_VARS=+A +B is sourced as EXTRA_ENV_VARS=+A and then a
	# command named +B. Catch that before source so it isn't "command not found".
	if grep -Eq '^[[:space:]]*EXTRA_ENV_VARS=[^"'\''#].*[[:space:]]' "$CONFIG_PATH"; then
		echo "EXTRA_ENV_VARS in $CONFIG_PATH contains spaces but isn't quoted."
		echo "Use EXTRA_ENV_VARS=\"+NAME +OTHER\" or commas: EXTRA_ENV_VARS=+NAME,+OTHER"
		exit 1
	fi
	# shellcheck disable=SC1090
	source "$CONFIG_PATH"
}

################################################################################
# gpg for backups
#
# GPG_PASSPHRASE (optional operator secret) makes gpg non-interactive
# (--batch --passphrase-fd, never argv or a file) so the GUI, which has no TTY
# for pinentry, can drive it; unset, gpg prompts as it always did. Don't call
# bare `gpg -c` / `gpg -d` anywhere else: this is the only thing keeping the
# GUI's fully non-interactive flow working.

# gsd_gpg_decrypt OUT_FILE GPG_FILE
gsd_gpg_decrypt() {
	if [[ -n "$GPG_PASSPHRASE" ]]; then
		gpg --batch --yes --pinentry-mode loopback --passphrase-fd 3 -d --output "$1" "$2" 3<<< "$GPG_PASSPHRASE"
	else
		gpg -d --output "$1" "$2"
	fi
}

# gsd_gpg_encrypt OUT_GPG PLAIN_FILE
gsd_gpg_encrypt() {
	if [[ -n "$GPG_PASSPHRASE" ]]; then
		gpg --batch --yes --pinentry-mode loopback --passphrase-fd 3 -c --output "$1" "$2" 3<<< "$GPG_PASSPHRASE"
	else
		gpg -c --output "$1" "$2"
	fi
}

################################################################################
# where the game actually is
#
# TARGET in deploy.conf is only the default for the next deploy. Where a game
# really is gets written to games/APP/deployed-to (one word: digitalocean or
# holocron) when a create finishes and removed when a delete does, so a game
# deployed to the other target with --target, from the CLI or the GUI, is still
# found by delete/redeploy/funnel and the status checks. Games deployed before
# the record existed have none and fall back to deploy.conf's TARGET.
# Needs GAME_CONFIG_DIR (games/APP_NAME).

# gsd_record_deployment TARGET
gsd_record_deployment() {
	mkdir -p "$GAME_CONFIG_DIR"
	printf '%s
' "$1" > "$GAME_CONFIG_DIR/deployed-to"
}

gsd_clear_deployment() {
	rm -f "$GAME_CONFIG_DIR/deployed-to"
}

# Prints the recorded target, or nothing when there is no (valid) record.
gsd_read_deployment() {
	local record="$GAME_CONFIG_DIR/deployed-to" recorded
	[[ -f "$record" ]] || return 0
	recorded=$(head -n 1 "$record" | tr -d '[:space:]')
	case "$recorded" in
		digitalocean | holocron) printf '%s' "$recorded" ;;
		*) echo "Ignoring $record: it should say digitalocean or holocron." >&2 ;;
	esac
}

# Sets TARGET for a script that acts on an existing deployment (delete,
# redeploy, funnel): where the record says the game is, else deploy.conf's
# TARGET, else digitalocean. Call it after deploy.conf is loaded.
gsd_resolve_target() {
	local recorded
	recorded=$(gsd_read_deployment)
	TARGET="${TARGET:-digitalocean}"
	if [[ -n "$recorded" ]]; then
		if [[ "$recorded" != "$TARGET" ]]; then
			echo "This game is deployed to $recorded ($GAME_CONFIG_DIR/deployed-to); deploy.conf's TARGET is $TARGET. Going by where it is deployed."
		fi
		TARGET="$recorded"
	fi
}
