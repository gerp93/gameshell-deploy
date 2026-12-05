#!/usr/bin/env bash
################################################################################
# The DigitalOcean target: a MariaDB droplet plus a DigitalOcean App Platform
# app, driven with doctl. Sourced by create.sh, delete.sh and redeploy.sh when
# TARGET is "digitalocean" (the default), never run on its own. Sits next to
# targets/holocron.sh and follows the same contract: one function per script,
# digitalocean_create / digitalocean_delete / digitalocean_redeploy, called
# after the script has parsed its arguments, passed the allowed-apps gate and
# loaded deploy.conf. The steps shared with other targets or scripts are in
# lib/.
#
# Everything here is generic: no game names, no game-specific values (those come
# from deploy.conf). The functions keep the scripts' original narration and use
# the same script-level variables (flags, deploy.conf values) the entry scripts
# set; they exit the script on any problem, like the code they were moved from.
#
# Operator secrets (environment): DEPLOY_SQL_USER, DEPLOY_SQL_PASSWORD, any names
# in EXTRA_ENV_VARS, and optionally GPG_PASSPHRASE; see create.sh.
################################################################################

################################################################################
# helpers (also called from the entry scripts)

# Prints DigitalOcean SSH key names whose key also exists on this machine,
# either as ~/.ssh/*.pub or loaded in ssh-agent. Matches by MD5 fingerprint
# (via ssh-keygen -lf), not by the raw public-key blob: doctl's
# `compute ssh-key list` has no PublicKey column — asking for one via
# --format doesn't error, it silently prints the literal string "<nil>" for
# every row, which used to make this match nothing at all. FingerPrint is a
# real column and ssh-keygen -E md5 produces the same colon-hex form doctl
# reports it in.
print_local_do_ssh_keys() {
	local fingerprints
	fingerprints=$(
		{
			for pub in "$HOME"/.ssh/*.pub; do
				[[ -f "$pub" ]] || continue
				ssh-keygen -lf "$pub" -E md5 2>/dev/null | awk '{print $2}'
			done
			while IFS= read -r identity || [[ -n "$identity" ]]; do
				[[ -n "$identity" ]] || continue
				printf '%s\n' "$identity" | ssh-keygen -lf - -E md5 2>/dev/null | awk '{print $2}'
			done < <(ssh-add -L 2>/dev/null || true)
		} | sed 's/^MD5://' | grep -v '^$' | sort -u || true
	)
	[[ -n "$fingerprints" ]] || return 0
	doctl compute ssh-key list --format=Name,FingerPrint --no-header | while IFS= read -r line || [[ -n "$line" ]]; do
		[[ -n "$line" ]] || continue
		fp=$(printf '%s\n' "$line" | awk '{print $2}')
		[[ -n "$fp" ]] || continue
		if printf '%s\n' "$fingerprints" | grep -qxF "$fp"; then
			printf '%s\n' "$(printf '%s\n' "$line" | awk '{print $1}')"
		fi
	done
}

# Prints "SLUG\tNAME" for every region offering at least one of the tiers
# above. Only ever called once TIER_REGIONS has been populated — an empty
# TIER_REGIONS means availability couldn't be determined, which is handled
# as an error at the point of computation rather than silently degrading
# into "every region qualifies" here.
print_available_regions() {
	doctl compute region list --format=Slug,Name --no-header | while read -r RSLUG RNAME; do
		if echo "$TIER_REGIONS" | grep -qx "$RSLUG"; then
			printf '%s\t%s\n' "$RSLUG" "$RNAME"
		fi
	done
}

# Fetches the newest commit of the branch (as new-head) and the deployed commit
# into WORK_DIR, so they can be counted and diffed. The deployed commit comes
# from GIT_REPO — that's what App Platform built — while new-head comes from
# wherever the newest code is. Fails quietly (returns non-zero) so callers can
# skip the comparison rather than block on it.
fetch_range() {
	git -C "$WORK_DIR" fetch -q "$LATEST_SOURCE_URL" "$GIT_BRANCH":new-head 2>/dev/null &&
		git -C "$WORK_DIR" fetch -q "$GIT_REPO_URL" "$DEPLOYED_SHA" 2>/dev/null
}

# Prints "file: line" for each destructive SQL line added between the deployed
# commit and new-head. The game re-runs its whole SQL manifest on startup, so
# SQL added since the deployed commit is what will run against the live
# database. Additive changes (CREATE TABLE IF NOT EXISTS, ADD COLUMN IF NOT
# EXISTS) are routine; what deserves a pause is anything that removes or
# rewrites data or columns, since the still-running old version may break
# against it and only the backup can undo it. Only *added* lines count, so a
# long-standing idempotent DROP ... IF EXISTS that re-runs on every boot
# doesn't trip it, and comment lines are ignored. This is a heuristic, not a
# parser; ON DELETE CASCADE and the like are deliberately not matched.
scan_destructive_sql() {
	git -C "$WORK_DIR" diff -U0 --no-color "$DEPLOYED_SHA" new-head -- '*.sql' | awk '
		/^\+\+\+ / { file = substr($0, 7); next }
		/^\+/ {
			line = substr($0, 2)
			if (line ~ /^[ \t]*--/) next
			u = toupper(line)
			if (u ~ /DROP[ \t]+(COLUMN|TABLE|INDEX|KEY|CONSTRAINT|FOREIGN)/ || u ~ /TRUNCATE/ || u ~ /^[ \t]*(DELETE|UPDATE)[ \t]/ || u ~ /[ \t](MODIFY|CHANGE)[ \t]/) {
				print file ": " line
			}
		}
	'
}

################################################################################
# create.sh

# Everything create.sh does for a DigitalOcean deploy, after deploy.conf is loaded.
digitalocean_create() {
	# Optional: space-separated env var names copied from the operator's
	# environment onto the DO app. Empty means SQL creds only.
	EXTRA_ENV_VARS="${EXTRA_ENV_VARS:-}"

	DROPLET_REGION="${DROPLET_REGION:-nyc3}"
	# --region overrides deploy.conf for this run only — the tracked config is
	# never rewritten, so a one-off deploy elsewhere doesn't silently become the
	# game's new permanent region.
	if [[ -n "$REGION_FLAG" ]]; then
		DROPLET_REGION="$REGION_FLAG"
	fi
	DROPLET_IMAGE="${DROPLET_IMAGE:-centos-stream-10-x64}"
	DROPLET_NAME="$APP_NAME-database"

	################################################################################
	# get price tier
	#
	# These AMD droplet sizes aren't sold in every DO region (notably not in
	# nyc3, the default DROPLET_REGION), so `doctl compute droplet create` can
	# fail with a 422 for a tier that looks fine here. The 3 arrays below are
	# parallel and index-aligned (TIER_SLUGS[i]/TIER_APP_SIZES[i]/TIER_LABELS[i]
	# all describe the same tier) — this is the one place tier definitions live;
	# everything downstream, including the 422 handling later, reads from here.
	#
	# This runs before the operator-secrets/backup/fork-sync sections below on
	# purpose: it's a pure read-only check against DROPLET_REGION (from
	# deploy.conf) and doesn't need DEPLOY_SQL_USER/PASSWORD or anything else,
	# so a bad region/tier combination (or a --list-tiers query) fails fast
	# without requiring secrets to be set first.

	if [ "$QUERY_ONLY" -eq 0 ]; then
		echo "----------------------------------------"
	fi

	TIER_SLUGS=("s-1vcpu-1gb-amd" "s-2vcpu-4gb-amd" "s-4vcpu-8gb-amd")
	TIER_APP_SIZES=("basic-xs" "basic-s" "basic-m")
	TIER_LABELS=("\$17/month, \$0.02518/hour" "\$48/month, \$0.07155/hour" "\$96/month, \$0.14273/hour")

	# AVAILABLE_TIERS holds indices into TIER_SLUGS/TIER_APP_SIZES/TIER_LABELS
	# (not the tiers themselves, and not 1-based tier numbers) — it's whatever
	# subset of 0/1/2 the region check below found available.
	TIER_REGIONS=""
	if ! command -v jq >/dev/null 2>&1; then
		# The --list-* query modes must never guess. Their whole purpose is
		# telling a caller what's actually available, and answering "all of
		# them, everywhere" unchecked renders in a GUI as a confident list of
		# tiers and regions that will 422 at create time — worse than saying
		# nothing. Interactive CLI use keeps the permissive fallback below,
		# where the operator sees the warning and the API is the final judge.
		if [ "$QUERY_ONLY" -eq 1 ]; then
			echo "jq is required for --list-tiers/--list-regions: it parses 'doctl compute size list' output to determine which tiers a region actually offers. Install jq (e.g. 'sudo apt install jq' on Debian/Ubuntu, 'brew install jq' on macOS) and try again." >&2
			exit 3
		fi
		echo "*** No jq found, skipping tier availability pre-check ***"
		echo "Install jq (e.g. 'brew install jq' on macOS, 'apt install jq' on Debian/Ubuntu) to run the tier availability pre-check against the configured region on future runs."
		AVAILABLE_TIERS=(0 1 2) # no check ran, so assume all 3 are valid like before
	else
		# "slug region" pairs, one per line, covering all 3 tiers at once. This
		# doesn't depend on DROPLET_REGION, so it's fetched once even if the loop
		# below retries with a different region.
		TIER_SLUGS_JSON=$(printf '%s\n' "${TIER_SLUGS[@]}" | jq -R . | jq -s .)
		TIER_REGION_PAIRS=$(doctl compute size list -o json | jq -r --argjson slugs "$TIER_SLUGS_JSON" '
			.[] | select(.slug as $s | $slugs | index($s)) | .slug as $s | .regions[] | "\($s) \(.)"
		')
		TIER_REGIONS=$(echo "$TIER_REGION_PAIRS" | awk '{print $2}' | sort -u)

		check_available_tiers() {
			AVAILABLE_TIERS=()
			for i in 0 1 2; do
				if echo "$TIER_REGION_PAIRS" | grep -qx "${TIER_SLUGS[$i]} $DROPLET_REGION"; then
					AVAILABLE_TIERS+=("$i")
				fi
			done
		}

		# No pairs means the size lookup told us nothing — a doctl hiccup, an
		# auth/rate-limit failure, or an API shape change. Treating that as
		# "no constraints" would quietly hand back every region and every tier,
		# which is exactly how nyc3 (which sells none of these sizes) ends up
		# offered as a valid choice. Query modes fail loudly instead; the
		# interactive path degrades to the same permissive fallback as no-jq,
		# where the operator sees the warning and the API is the final judge.
		if [[ -z "$TIER_REGION_PAIRS" ]]; then
			if [ "$QUERY_ONLY" -eq 1 ]; then
				echo "Could not determine tier availability: 'doctl compute size list' returned no data for the expected sizes (${TIER_SLUGS[*]}). Check that doctl is authenticated and reachable, then try again." >&2
				exit 4
			fi
			echo "*** Could not determine tier availability from 'doctl compute size list' — skipping the pre-check ***"
			AVAILABLE_TIERS=(0 1 2)
		elif [ "$QUERY_ONLY" -eq 1 ]; then
			# Query mode: check once against the configured region and report
			# whatever is found (possibly nothing) — no interactive region retry.
			check_available_tiers
		else
			echo "Checking which price tiers are currently available in region $DROPLET_REGION..."
			check_available_tiers
			while [ ${#AVAILABLE_TIERS[@]} -eq 0 ]; do
				echo "None of the pre-defined price tiers (${TIER_SLUGS[*]}) are available in the configured region ($DROPLET_REGION)"
				echo "Set DROPLET_REGION in games/$APP_NAME_ARG/deploy.conf, or choose a different region below:"
				echo "Other Regions where at least one of these tiers is currently available:"
				print_available_regions | while IFS=$'\t' read -r RSLUG RNAME; do
					echo "  $RSLUG - $RNAME"
				done
				read -p "Enter a different region code to check (or leave blank to abort): " NEW_DROPLET_REGION
				if [[ -z "$NEW_DROPLET_REGION" ]]; then
					echo "Update DROPLET_REGION in games/$APP_NAME_ARG/deploy.conf to one of the above and try again."
					exit 1
				fi
				DROPLET_REGION="$NEW_DROPLET_REGION"
				echo "Checking which price tiers are currently available in region $DROPLET_REGION..."
				check_available_tiers
			done
		fi
	fi

	if [ "$LIST_REGIONS" -eq 1 ]; then
		print_available_regions
		exit 0
	fi

	if [ "$LIST_TIERS" -eq 1 ]; then
		for i in "${AVAILABLE_TIERS[@]}"; do
			printf '%s\t%s\t%s\t%s\n' "$((i + 1))" "${TIER_SLUGS[$i]}" "${TIER_APP_SIZES[$i]}" "${TIER_LABELS[$i]}"
		done
		exit 0
	fi

	if [[ -n "$PRICE_TIER_FLAG" ]]; then
		# --tier is always the stable 1-based tier number (matching TIER_SLUGS),
		# never the position in the filtered menu below — that position shifts
		# depending on region availability, so a fixed flag value can't target it
		# reliably. --list-tiers reports the same stable numbering.
		if ! [[ "$PRICE_TIER_FLAG" =~ ^[0-9]+$ ]] || [ "$PRICE_TIER_FLAG" -lt 1 ] || [ "$PRICE_TIER_FLAG" -gt 3 ]; then
			echo "Invalid --tier value: $PRICE_TIER_FLAG (must be 1, 2, or 3)"
			exit 1
		fi
		TIER_INDEX=$((PRICE_TIER_FLAG - 1))
		if ! printf '%s\n' "${AVAILABLE_TIERS[@]}" | grep -qx "$TIER_INDEX"; then
			echo "Tier $PRICE_TIER_FLAG (${TIER_SLUGS[$TIER_INDEX]}) is not available in region $DROPLET_REGION."
			echo "Available tiers in this region:"
			for i in "${AVAILABLE_TIERS[@]}"; do
				echo "  $((i + 1))) ${TIER_LABELS[$i]}"
			done
			exit 1
		fi
		echo "Price tier: $PRICE_TIER_FLAG (${TIER_LABELS[$TIER_INDEX]}) (from --tier)"
	else
		echo "Choose price tier to host:"
		for n in "${!AVAILABLE_TIERS[@]}"; do
			i="${AVAILABLE_TIERS[$n]}"
			echo "$((n + 1))) ${TIER_LABELS[$i]}"
		done
		read -p "Choice: " PRICE_TIER_CHOICE

		if ! [[ "$PRICE_TIER_CHOICE" =~ ^[0-9]+$ ]] || [ "$PRICE_TIER_CHOICE" -lt 1 ] || [ "$PRICE_TIER_CHOICE" -gt "${#AVAILABLE_TIERS[@]}" ]; then
			echo "Invalid price tier choice"
			exit 1
		fi

		# PRICE_TIER_CHOICE is the displayed 1..N menu position; map it back
		# through AVAILABLE_TIERS to the real index into TIER_SLUGS/TIER_APP_SIZES.
		TIER_INDEX="${AVAILABLE_TIERS[$((PRICE_TIER_CHOICE - 1))]}"
	fi
	DROPLET_SIZE="${TIER_SLUGS[$TIER_INDEX]}"
	APP_SIZE="${TIER_APP_SIZES[$TIER_INDEX]}"

	################################################################################
	# check operator secrets

	if [[ -z "$DEPLOY_SQL_USER" ]]; then
		echo "Environment variable not found: DEPLOY_SQL_USER"
		exit 1
	fi

	if [[ -z "$DEPLOY_SQL_PASSWORD" ]]; then
		echo "Environment variable not found: DEPLOY_SQL_PASSWORD"
		exit 1
	fi

	# EXTRA_ENV_VARS names are resolved (optional ENV_VAR_PREFIX concat) and
	# required here, before the droplet is created, so a missing API key fails
	# the same way a missing SQL password does — not after there are cloud
	# resources to clean up. Commas count as separators so a pasted "A, B"
	# list isn't one invalid name ending in a comma.
	EXTRA_ENV_RESOLVED=()
	EXTRA_ENV_VARS="${EXTRA_ENV_VARS//,/ }"
	if [[ -n "${EXTRA_ENV_VARS// }" ]]; then
		for extra_token in $EXTRA_ENV_VARS; do
			if [[ "$extra_token" == +* ]]; then
				extra_name="${extra_token#+}"
				if [[ -z "$extra_name" ]]; then
					echo "Invalid EXTRA_ENV_VARS name: +"
					echo "A leading '+' concatenates ENV_VAR_PREFIX onto the rest of the name."
					exit 1
				fi
				extra_key="${ENV_VAR_PREFIX}_${extra_name}"
			else
				extra_key="$extra_token"
			fi
			if ! [[ "$extra_key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
				echo "Invalid EXTRA_ENV_VARS name: $extra_token (resolves to $extra_key)"
				echo "Names must be alphanumeric-plus-underscore identifiers."
				exit 1
			fi
			# When the GUI passes EXTRA_ENV_YAML_FILE, values live in that file
			# rather than the environment — WSL `env KEY=VAL` argv is how API
			# keys were getting dropped. CLI use still requires the env vars.
			if [[ -z "${EXTRA_ENV_YAML_FILE:-}" ]]; then
				if [[ -z "${!extra_key}" ]]; then
					echo "Environment variable not found: $extra_key"
					echo "Set it in the environment (same as DEPLOY_SQL_USER/PASSWORD). deploy.conf lists the name only."
					exit 1
				fi
				if [[ "${!extra_key}" == *$'\n'* || "${!extra_key}" == *$'\r'* ]]; then
					echo "Environment variable $extra_key contains a newline; refusing to put it in the app spec."
					exit 1
				fi
			fi
			EXTRA_ENV_RESOLVED+=("$extra_key")
		done
	fi

	if [[ -n "${EXTRA_ENV_YAML_FILE:-}" ]]; then
		if [[ ! -f "$EXTRA_ENV_YAML_FILE" ]]; then
			echo "EXTRA_ENV_YAML_FILE not found: $EXTRA_ENV_YAML_FILE"
			exit 1
		fi
		for extra_key in "${EXTRA_ENV_RESOLVED[@]}"; do
			if ! grep -Eq "^  - key: ${extra_key}$" "$EXTRA_ENV_YAML_FILE"; then
				echo "EXTRA_ENV_YAML_FILE is missing $extra_key"
				exit 1
			fi
		done
	fi

	################################################################################
	# resolve the branch to deploy
	#
	# GIT_BRANCH is optional. Left blank it resolves to the repo's own default
	# branch, detected the same way the fork-sync step below detects it — the
	# old card-judge-only script hardcoded "main" here, which silently deploys
	# the wrong branch for any repo whose default is something else.
	#
	# Resolved before the backup is decrypted and long before the droplet is
	# created, so a branch that doesn't exist fails here rather than after
	# there's a droplet to clean up.

	GIT_REPO_URL="https://github.com/$GIT_REPO.git"

	gsd_resolve_branch

	################################################################################
	# get latest database backup (optional)

	BACKUP_DIR="$GAME_CONFIG_DIR/backups"
	BACKUP_GPG_FILE=$(ls "$BACKUP_DIR"/*.gpg 2>/dev/null | tail -n 1 || true)
	BACKUP_SQL_PATH=""

	if [[ -z "$BACKUP_GPG_FILE" ]]; then
		echo "No *.gpg backup found in: $BACKUP_DIR (creating fresh database)"
	else
		BACKUP_SQL_PATH="${BACKUP_GPG_FILE::-4}"
		rm -f "$BACKUP_SQL_PATH"
		gsd_gpg_decrypt "$BACKUP_SQL_PATH" "$BACKUP_GPG_FILE"

		if [ ! -f "$BACKUP_SQL_PATH" ]; then
			echo "File not found: $BACKUP_SQL_PATH"
			exit 1
		fi
	fi

	################################################################################
	# render templates into temp copies (tracked templates are never mutated)
	#
	# Older versions of this script sed -i'd the secrets directly into the
	# tracked templates/*.sh|yaml and ran `git checkout --` on them afterward to
	# revert. That left real credentials sitting in a git-tracked file for the
	# whole run, with no cleanup if the script died before reaching the revert.
	# Rendering into a mktemp copy plus an EXIT trap means the tracked template
	# is never touched and the copy is deleted no matter how the script exits.

	SETUP_SCRIPT_PATH=$(mktemp)
	APP_SPEC_PATH=$(mktemp)
	trap 'rm -f "$SETUP_SCRIPT_PATH" "$APP_SPEC_PATH"' EXIT

	sed \
		-e "s/REPLACE_SQL_USER/${DEPLOY_SQL_USER}/g" \
		-e "s/REPLACE_SQL_PASSWORD/${DEPLOY_SQL_PASSWORD}/g" \
		-e "s/REPLACE_DB_NAME/${DB_NAME}/g" \
		"$OPS_DIR/templates/setup.sh" > "$SETUP_SCRIPT_PATH"

	################################################################################
	# sync fork with upstream if configured
	#
	# GIT_REPO/GIT_UPSTREAM are just "owner/name" strings — no local checkout of
	# the game repo exists anywhere in this flow, so this syncs the two remotes
	# directly through a throwaway git dir rather than cd-ing into a checkout.

	if [[ -n "$GIT_UPSTREAM" && "$GIT_UPSTREAM" != "$GIT_REPO" ]]; then
		echo "----------------------------------------"
		echo "Checking Fork Sync ($GIT_REPO vs $GIT_UPSTREAM, branch $GIT_BRANCH)..."

		SYNC_DIR=$(mktemp -d)
		trap 'rm -rf "$SYNC_DIR"; rm -f "$SETUP_SCRIPT_PATH" "$APP_SPEC_PATH"' EXIT
		( cd "$SYNC_DIR" && git init -q )
		gsd_sync_fork "$SYNC_DIR"
	fi

	################################################################################
	# get ssh key

	echo "----------------------------------------"
	# Loops only when SSH_KEY_NAME_FLAG is unset (interactive CLI use, no
	# --ssh-key) — an ambiguous/unknown name there re-prompts instead of just
	# failing. --ssh-key is how the GUI drives this, non-interactively with no
	# TTY to prompt on, so that path still exits on the first bad name; never
	# add a retry loop that also fires when SSH_KEY_NAME_FLAG is set, or a GUI
	# run would hang waiting on stdin that never comes.
	while true; do
		if [[ -n "$SSH_KEY_NAME_FLAG" ]]; then
			SSH_KEY_NAME="$SSH_KEY_NAME_FLAG"
			echo "SSH Key Name: $SSH_KEY_NAME (from --ssh-key)"
		else
			echo "Which of the following SSH Keys should have access to the database droplet?"
			echo "(Only keys that also exist on this computer — ~/.ssh or ssh-agent — are listed.)"
			LOCAL_DO_KEYS=$(print_local_do_ssh_keys)
			if [[ -z "$LOCAL_DO_KEYS" ]]; then
				echo "No DigitalOcean SSH keys match a key on this machine."
				echo "Add this PC's public key to the DigitalOcean account, or copy the matching private key into ~/.ssh / ssh-agent."
				exit 1
			fi
			printf '%s\n' "$LOCAL_DO_KEYS"
			read -p "SSH Key Name: " SSH_KEY_NAME
		fi
		if [[ -z "$SSH_KEY_NAME" ]]; then
			echo "SSH Key Name not provided"
			exit 1
		fi

		# grep -c exits 1 (a "failure" under set -e) when it counts zero matches,
		# even though it prints "0" correctly — every grep -c here is `|| true`'d
		# so a zero count is reported, not treated as a script-aborting error.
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

		# SSH_KEY_NAME matched more than one key as a substring (e.g. "foo" also
		# matching "foo-bar") — only proceed if exactly one match is the exact
		# name typed. Otherwise SSH_KEY_ID would end up holding multiple IDs
		# glued together across a newline, which silently corrupts --ssh-keys
		# on droplet create below and can leave the droplet with no usable SSH
		# key attached at all.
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

	if ! print_local_do_ssh_keys | grep -qxF "$SSH_KEY_RESOLVED_NAME"; then
		echo "DigitalOcean SSH key \"$SSH_KEY_RESOLVED_NAME\" is not on this machine (no matching ~/.ssh/*.pub or ssh-agent identity)."
		echo "Pick a key this computer can use, or copy the private key here."
		exit 1
	fi

	################################################################################
	# create droplet

	echo "----------------------------------------"
	echo "Creating Droplet..."

	if doctl compute droplet list --format=Name --no-header | grep -q "$DROPLET_NAME"; then
		echo "Droplet already exists"
		exit 1
	fi

	# stdout is only the IP (--format=PublicIPv4 --no-header). doctl's progress
	# notices and errors go to stderr, so keep that in a separate file: folding it
	# into the IP (an earlier `2>&1`) left DROPLET_IP holding a notice, and every
	# later ssh failed with "hostname contains invalid characters".
	DROPLET_CREATE_ERR_PATH=$(mktemp)
	set +e
	DROPLET_IP=$(
		doctl compute droplet create "$DROPLET_NAME" \
			--ssh-keys="$SSH_KEY_ID" \
			--region="$DROPLET_REGION" \
			--image="$DROPLET_IMAGE" \
			--size="$DROPLET_SIZE" \
			--user-data-file="$SETUP_SCRIPT_PATH" \
			--format=PublicIPv4 \
			--no-header \
			--wait 2>"$DROPLET_CREATE_ERR_PATH"
	)
	DROPLET_CREATE_STATUS=$?
	set -e
	DROPLET_CREATE_ERR=$(cat "$DROPLET_CREATE_ERR_PATH")
	rm -f "$DROPLET_CREATE_ERR_PATH"

	if [ "$DROPLET_CREATE_STATUS" -ne 0 ]; then
		echo "$DROPLET_CREATE_ERR"
		echo "$DROPLET_IP"
		if echo "$DROPLET_CREATE_ERR$DROPLET_IP" | grep -q "Size is not available in this region"; then
			echo "DROPLET_SIZE ($DROPLET_SIZE) is not available in region ($DROPLET_REGION)."
			echo "Update DROPLET_REGION in games/$APP_NAME_ARG/deploy.conf to a region that supports this size and try again."
			if ! command -v jq >/dev/null 2>&1; then
				echo "Install jq (e.g. 'brew install jq' on macOS, 'apt install jq' on Debian/Ubuntu) to catch this ahead of time via the tier availability pre-check."
			fi
		fi
		exit 1
	fi

	# Anything that is not a bare IPv4 address (empty, or stray text) is looked up
	# again from the droplet list rather than handed to ssh.
	DROPLET_IP=$(printf '%s' "$DROPLET_IP" | tr -d '[:space:]')
	if ! [[ "$DROPLET_IP" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
		sleep 10
		DROPLET_IP=$(doctl compute droplet list --format=PublicIPv4,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
		if [[ -z "$DROPLET_IP" ]]; then
			echo "Droplet IP not found"
			exit 1
		fi
	fi

	DROPLET_ID=$(doctl compute droplet list --format=ID,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
	if [[ -z "$DROPLET_ID" ]]; then
		echo "Droplet ID not found"
		exit 1
	fi

	echo "Droplet Created"

	################################################################################
	# finish droplet setup
	#
	# setup.sh touches /root/.gameshell-setup-complete once MariaDB is up.
	# Poll for it over SSH rather than watching for the droplet to power itself
	# off and back on — same "provisioning is truly done" signal (SSH can come
	# up before the long `dnf upgrade` finishes, so SSH reachability alone
	# isn't enough), without the poweroff/power-on round trip that used to add
	# several minutes on top of an already-slow upgrade.
	#
	# Arithmetic: `((n--))` when n hits 0 is a failing command under `set -e`
	# and aborted the timeout path instead of deleting the droplet. Use $(( )).
	#
	# setup.sh runs as cloud-init user-data, so its output (dnf, mariadb) lands in
	# /var/log/cloud-init-output.log. A timeout used to delete the droplet and take
	# the only evidence with it, leaving "never finished setup" with no cause. Each
	# wait now shows the log's last line, and the timeout prints its tail before
	# deleting. Both are best-effort (`|| true`): they never change the outcome.

	echo "----------------------------------------"
	echo "Finishing Droplet Setup..."

	SETUP_LOG_PATH=/var/log/cloud-init-output.log
	SETUP_CHECKS_REMAINING=40
	until ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no root@"$DROPLET_IP" "test -f /root/.gameshell-setup-complete"; do
		SETUP_CHECKS_REMAINING=$((SETUP_CHECKS_REMAINING - 1))
		if [ "$SETUP_CHECKS_REMAINING" -le 0 ]; then
			echo "Droplet never finished setup. Last output of its setup log ($SETUP_LOG_PATH):"
			ssh -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=no root@"$DROPLET_IP" \
				"cloud-init status 2>&1; tail -n 60 $SETUP_LOG_PATH 2>&1" || echo "(could not read the setup log over ssh)"
			echo "Deleting droplet..."
			doctl compute droplet delete "$DROPLET_ID" --force
			echo "Droplet Deleted"
			exit 1
		fi
		SETUP_LAST_LINE=$(ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no root@"$DROPLET_IP" \
			"tail -c 300 $SETUP_LOG_PATH 2>/dev/null | tr '\r' '\n' | tail -n 1" 2>/dev/null || true)
		echo "Droplet setup not finished yet, waiting 15 seconds... ${SETUP_LAST_LINE:+(setup log: $SETUP_LAST_LINE)}"
		sleep 15s
	done

	echo "Droplet Finished Setup"

	################################################################################
	# restore database from backup (if available)

	echo "----------------------------------------"

	if [[ -n "$BACKUP_SQL_PATH" ]]; then
		echo "Restoring Database from Backup..."
		scp -o StrictHostKeyChecking=no "$BACKUP_SQL_PATH" root@"$DROPLET_IP":/root/restore.sql >/dev/null 2>&1
		ssh root@"$DROPLET_IP" "mariadb $DB_NAME < /root/restore.sql"
		echo "Database Restored"
	else
		echo "Creating Fresh Database..."
		ssh root@"$DROPLET_IP" "mariadb -e 'CREATE DATABASE IF NOT EXISTS $DB_NAME;'"
		echo "Database Created (app will initialize schema on startup)"
	fi

	################################################################################
	# create app

	echo "----------------------------------------"

	if doctl apps list --format=Spec.Name --no-header | grep -q "$APP_NAME"; then
		echo "App already exists"
		exit 1
	fi

	sed \
		-e "s/REPLACE_APP_NAME/${APP_NAME}/g" \
		-e "s/REPLACE_ENV_VAR_PREFIX/${ENV_VAR_PREFIX}/g" \
		-e "s/REPLACE_SQL_HOST/${DROPLET_IP}/g" \
		-e "s/REPLACE_SQL_USER/${DEPLOY_SQL_USER}/g" \
		-e "s/REPLACE_SQL_PASSWORD/${DEPLOY_SQL_PASSWORD}/g" \
		-e "s/REPLACE_DB_NAME/${DB_NAME}/g" \
		-e "s/REPLACE_HTTP_PORT/${HTTP_PORT}/g" \
		-e "s/REPLACE_APP_SIZE/${APP_SIZE}/g" \
		-e "s|REPLACE_GIT_REPO|${GIT_REPO}|g" \
		-e "s|REPLACE_GIT_BRANCH|${GIT_BRANCH}|g" \
		"$OPS_DIR/templates/spec.yaml" > "$APP_SPEC_PATH"

	# Extra env vars are appended to the rendered spec rather than going
	# through sed: their values can contain `/` or `|` (the delimiters the
	# substitutions above use), and they aren't known at template-authoring
	# time. Inserted immediately before the service's `github:` block, which
	# follows `envs:` in templates/spec.yaml — same indent as the SQL envs
	# above it. Strip CR so a Windows checkout of spec.yaml still matches
	# `  github:` (CRLF is why SQL sed-substitutions always landed and extra
	# keys sometimes never got inserted). Values are double-quoted YAML
	# scalars so `#`, `:`, etc. in an API key don't get parsed as YAML.
	#
	# The GUI passes EXTRA_ENV_YAML_FILE (already in this YAML shape). CLI
	# still builds the same block from ${!extra_key}. Either way the keys end
	# up in the spec the same way SQL_HOST/USER/PASSWORD/DATABASE do.
	if [[ ${#EXTRA_ENV_RESOLVED[@]} -gt 0 || -n "${EXTRA_ENV_YAML_FILE:-}" ]]; then
		echo "Injecting Extra Env Vars..."
		if [[ -n "${EXTRA_ENV_YAML_FILE:-}" ]]; then
			while IFS= read -r extra_key; do
				echo "  $extra_key"
			done < <(grep -E '^  - key: ' "$EXTRA_ENV_YAML_FILE" | sed 's/^  - key: //')
		else
			for extra_key in "${EXTRA_ENV_RESOLVED[@]}"; do
				echo "  $extra_key"
			done
		fi
		EXTRA_SPEC_PATH=$(mktemp)
		# This tempfile holds API keys, same as APP_SPEC_PATH holds the SQL
		# password — extend the EXIT trap rather than replacing it, so the
		# fork-sync dir (if any) is still cleaned up.
		if [[ -n "${SYNC_DIR:-}" ]]; then
			trap 'rm -rf "$SYNC_DIR"; rm -f "$SETUP_SCRIPT_PATH" "$APP_SPEC_PATH" "$EXTRA_SPEC_PATH"' EXIT
		else
			trap 'rm -f "$SETUP_SCRIPT_PATH" "$APP_SPEC_PATH" "$EXTRA_SPEC_PATH"' EXIT
		fi
		INSERTED=0
		while IFS= read -r line || [[ -n "$line" ]]; do
			line="${line%$'\r'}"
			if [[ $INSERTED -eq 0 && "$line" == "  github:" ]]; then
				if [[ -n "${EXTRA_ENV_YAML_FILE:-}" ]]; then
					cat "$EXTRA_ENV_YAML_FILE"
				else
					for extra_key in "${EXTRA_ENV_RESOLVED[@]}"; do
						extra_val="${!extra_key}"
						escaped=${extra_val//\\/\\\\}
						escaped=${escaped//\"/\\\"}
						printf '  - key: %s\n    scope: RUN_AND_BUILD_TIME\n    value: "%s"\n' "$extra_key" "$escaped"
					done
				fi
				INSERTED=1
			fi
			printf '%s\n' "$line"
		done < "$APP_SPEC_PATH" > "$EXTRA_SPEC_PATH"
		mv "$EXTRA_SPEC_PATH" "$APP_SPEC_PATH"
		if [[ $INSERTED -eq 0 ]]; then
			echo "Could not inject EXTRA_ENV_VARS: no '  github:' marker in the rendered app spec"
			exit 1
		fi
		MISSING=0
		for extra_key in "${EXTRA_ENV_RESOLVED[@]}"; do
			if ! grep -q "key: ${extra_key}" "$APP_SPEC_PATH"; then
				echo "App spec is missing $extra_key after extra-env injection."
				MISSING=1
			fi
		done
		if [[ -n "${EXTRA_ENV_YAML_FILE:-}" ]]; then
			while IFS= read -r extra_key; do
				if ! grep -q "key: ${extra_key}" "$APP_SPEC_PATH"; then
					echo "App spec is missing $extra_key after extra-env injection."
					MISSING=1
				fi
			done < <(grep -E '^  - key: ' "$EXTRA_ENV_YAML_FILE" | sed 's/^  - key: //')
		fi
		if [[ $MISSING -ne 0 ]]; then
			exit 1
		fi
		echo "Extra Env Vars Injected"
	else
		echo "No EXTRA_ENV_VARS in deploy.conf and no EXTRA_ENV_YAML_FILE — app spec will only contain SQL credentials."
	fi

	APP_URL=$(
		doctl apps create \
			--spec="$APP_SPEC_PATH" \
			--format=DefaultIngress \
			--no-header \
			--wait
	)

	if [[ -z "$APP_URL" ]]; then
		sleep 10
		APP_URL=$(doctl apps list --format=DefaultIngress,Spec.Name --no-header | grep "$APP_NAME" | cut -d ' ' -f 1)
		if [[ -z "$APP_URL" ]]; then
			echo "App URL not found"
			exit 1
		fi
	fi

	echo "App URL: $APP_URL"

	################################################################################

	exit 0
}

################################################################################
# delete.sh

# Everything delete.sh does for a DigitalOcean teardown, after deploy.conf is loaded.
digitalocean_delete() {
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
}

################################################################################
# redeploy.sh

# Everything redeploy.sh does for a DigitalOcean redeploy, after deploy.conf is loaded.
digitalocean_redeploy() {
	DROPLET_NAME="$APP_NAME-database"
	BACKUP_DIR="$GAME_CONFIG_DIR/backups"
	GIT_REPO_URL="https://github.com/$GIT_REPO.git"

	# Where the newest code comes from: the upstream when this game is a fork (the
	# fork-sync step below pushes it into GIT_REPO before deploying), otherwise
	# GIT_REPO itself.
	GIT_UPSTREAM_URL=""
	LATEST_SOURCE_URL="$GIT_REPO_URL"
	if [[ -n "$GIT_UPSTREAM" && "$GIT_UPSTREAM" != "$GIT_REPO" ]]; then
		GIT_UPSTREAM_URL="https://github.com/$GIT_UPSTREAM.git"
		LATEST_SOURCE_URL="$GIT_UPSTREAM_URL"
	fi

	# Throwaway git dir: no local checkout of the game repo exists anywhere in
	# this flow, so every fetch/diff/push below goes through this instead.
	WORK_DIR=$(mktemp -d)
	git -C "$WORK_DIR" init -q
	SSH_IDENTITY_TEMP=""
	trap 'rm -rf "$WORK_DIR"; [[ -n "$SSH_IDENTITY_TEMP" ]] && rm -f "$SSH_IDENTITY_TEMP"' EXIT

	################################################################################
	# find the existing app
	#
	# Redeploy only makes sense for something create.sh already made, so a missing
	# app is an error here rather than something to create. (--check reports it as
	# a state instead, so a GUI can ask about a game that isn't deployed.)

	echo "----------------------------------------"
	APP_ID=$(doctl apps list --format=ID,Spec.Name --no-header | grep "$APP_NAME" | cut -d ' ' -f 1)
	if [[ -z "$APP_ID" ]]; then
		if [ "$CHECK_ONLY" -eq 1 ]; then
			printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t\n'
			exit 0
		fi
		echo "App not found: $APP_NAME"
		echo "Nothing to redeploy. Use ./create.sh $APP_NAME to deploy it first."
		exit 1
	fi
	echo "Found App: $APP_NAME ($APP_ID)"

	################################################################################
	# resolve the branch to deploy
	#
	# Same rules as create.sh: GIT_BRANCH if set (validated against the remote),
	# otherwise the repo's own default branch. The deployment itself builds
	# whatever branch the app spec was created with; this is the branch this
	# script syncs and scans, so it should match what create.sh deployed.

	gsd_resolve_branch

	################################################################################
	# what is deployed vs. what is out there
	#
	# doctl pretty-prints its JSON, so a plain grep finds the deployed commit
	# without jq (this repo has no jq dependency for a single lookup). Empty when
	# it can't be read; everything below treats that as "unknown", never an error.

	DEPLOYED_SHA=$(doctl apps get "$APP_ID" -o json | grep -o '"source_commit_hash": *"[0-9a-f]\{7,40\}"' | head -n 1 | sed 's/.*"\([0-9a-f]*\)"$/\1/')

	################################################################################
	# --check: report and stop
	#
	# Read-only and prompt-free, so a GUI can call it on every game selection (and
	# on a timer) without side effects. Everything is "best effort": a comparison
	# that can't be made becomes STATE=unknown with a NOTE, not a failure.

	if [ "$CHECK_ONLY" -eq 1 ]; then
		CHECK_STATE="unknown"
		CHECK_NOTE=""
		CHECK_COMMITS=""
		DESTRUCTIVE_SQL=""
		LATEST_SHA=$(git ls-remote "$LATEST_SOURCE_URL" "refs/heads/$GIT_BRANCH" 2>/dev/null | cut -f 1 | head -n 1)

		if [[ -z "$DEPLOYED_SHA" ]]; then
			CHECK_NOTE="could not read the deployed commit from DigitalOcean"
		elif [[ -z "$LATEST_SHA" ]]; then
			CHECK_NOTE="could not read branch $GIT_BRANCH from ${LATEST_SOURCE_URL#https://github.com/}"
		elif [[ "$LATEST_SHA" == "$DEPLOYED_SHA"* ]]; then
			CHECK_STATE="current"
		elif fetch_range; then
			CHECK_COMMITS=$(git -C "$WORK_DIR" rev-list --count "$DEPLOYED_SHA..new-head")
			if [[ "$CHECK_COMMITS" -gt 0 ]]; then
				CHECK_STATE="behind"
				DESTRUCTIVE_SQL=$(scan_destructive_sql)
			else
				# Different commit but nothing new on top of the deployed one:
				# the branch was rewound or the deployed commit is ahead of it.
				CHECK_STATE="current"
			fi
		else
			CHECK_STATE="behind"
			CHECK_NOTE="could not compare the commits, so SQL changes were not checked"
		fi

		printf 'REDEPLOY_CHECK\t%s\t%s\t%s\t%s\t%s\t%s\n' "$CHECK_STATE" "$DEPLOYED_SHA" "$LATEST_SHA" "$CHECK_COMMITS" "$GIT_BRANCH" "$CHECK_NOTE"
		if [[ -n "$DESTRUCTIVE_SQL" ]]; then
			while IFS= read -r sql_line; do
				printf 'REDEPLOY_CHECK_SQL\t%s\n' "$sql_line"
			done <<< "$DESTRUCTIVE_SQL"
		fi
		exit 0
	fi

	################################################################################
	# check for new commits on this checkout's remote (never pulls automatically)
	#
	# This is gameshell-deploy's own git history, not the game's — bug fixes and
	# behavior changes land here too, so a stale checkout can run with outdated
	# logic. Only warns and confirms; never fetches destructively or merges.

	gsd_check_checkout_freshness

	################################################################################
	# sync fork with upstream if configured
	#
	# GIT_REPO/GIT_UPSTREAM are just "owner/name" strings — no local checkout of
	# the game repo exists anywhere in this flow, so this syncs the two remotes
	# directly through the throwaway git dir rather than cd-ing into a checkout.

	if [[ -n "$GIT_UPSTREAM_URL" ]]; then
		echo "----------------------------------------"
		echo "Checking Fork Sync ($GIT_REPO vs $GIT_UPSTREAM, branch $GIT_BRANCH)..."

		gsd_sync_fork "$WORK_DIR"
	fi

	################################################################################
	# warn about destructive SQL in the commits about to ship
	#
	# See scan_destructive_sql above for what counts. Only ever warns and
	# confirms. Best effort: if the deployed commit can't be determined or
	# fetched, say so and carry on rather than blocking the redeploy.

	echo "----------------------------------------"
	echo "Checking Pending SQL Changes..."

	if [[ -z "$DEPLOYED_SHA" ]]; then
		echo "Could not determine the currently deployed commit, skipping SQL check."
	elif ! fetch_range; then
		echo "Could not fetch $GIT_BRANCH or deployed commit ${DEPLOYED_SHA:0:7} from GitHub, skipping SQL check."
	else
		NEW_SHA=$(git -C "$WORK_DIR" rev-parse new-head)
		if [[ "$DEPLOYED_SHA" == "$NEW_SHA" ]]; then
			echo "Deployed commit ${DEPLOYED_SHA:0:7} is already the latest on $GIT_BRANCH; no new SQL."
		else
			echo "Deployed ${DEPLOYED_SHA:0:7} -> latest ${NEW_SHA:0:7}"
			DESTRUCTIVE_SQL=$(scan_destructive_sql)
			if [[ -z "$DESTRUCTIVE_SQL" ]]; then
				echo "No destructive SQL added since the deployed commit."
			else
				echo "*** The new commits add SQL that removes or rewrites data/columns: ***"
				echo "$DESTRUCTIVE_SQL" | sed 's/^/  /'
				echo "It runs against the live database on startup. If the new build then fails,"
				echo "the old version keeps serving but may break against the changed schema;"
				echo "the backup below is the only way back."
				if [[ "$AUTO_YES" -eq 1 ]]; then
					echo "Auto-confirming (--yes)"
				else
					read -p "Continue with the redeploy? (y/N): " CONFIRM_DESTRUCTIVE
					if ! [[ "$CONFIRM_DESTRUCTIVE" =~ ^[Yy]$ ]]; then
						echo "Aborted. Nothing was deployed."
						exit 1
					fi
				fi
			fi
		fi
	fi

	################################################################################
	# back up the live database

	DROPLET_ID=$(doctl compute droplet list --format=ID,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
	BACKUP_GPG_PATH=""

	echo "----------------------------------------"
	if [[ -n "$BACKUP_FLAG" ]]; then
		BACKUP_DB=$( [[ "$BACKUP_FLAG" == "no" ]] && echo "n" || echo "y" )
		echo "Backup database? $BACKUP_DB (from --backup)"
	else
		read -p "Do you want to backup the database first? [Y/n]: " BACKUP_DB
	fi

	if [[ "$BACKUP_DB" == "n" ]]; then
		echo "Skipping backup."
	else
		if [[ -z "$DROPLET_ID" ]]; then
			echo "Droplet not found: $DROPLET_NAME"
			echo "Cannot back up. Re-run with --backup=no to redeploy anyway."
			exit 1
		fi

		gsd_do_resolve_ssh_identity "re-run with --backup=no"

		echo "----------------------------------------"
		echo "Backing Up Database..."

		mkdir -p "$BACKUP_DIR"
		BACKUP_SQL_PATH="$BACKUP_DIR/$(date +%Y%m%d%H%M%S)_backup_${APP_NAME}.sql"

		DROPLET_IP=$(doctl compute droplet list --format=PublicIPv4,Name --no-header | grep "$DROPLET_NAME" | cut -d ' ' -f 1)
		if [[ -z "$DROPLET_IP" ]]; then
			echo "Droplet IP not found"
			exit 1
		fi

		# Unlike delete.sh the database is live here (the app is still serving),
		# so --single-transaction takes a consistent InnoDB snapshot instead of
		# read-locking every table and stalling the game while the dump runs.
		gsd_do_fetch_dump "$DROPLET_IP" "--single-transaction" "Nothing was deployed. Re-run with --backup=no to redeploy without a backup."

		gsd_validate_dump "$BACKUP_SQL_PATH"

		BACKUP_GPG_PATH="$BACKUP_SQL_PATH".gpg
		rm -f "$BACKUP_GPG_PATH"
		gsd_gpg_encrypt "$BACKUP_GPG_PATH" "$BACKUP_SQL_PATH"

		if [ ! -f "$BACKUP_GPG_PATH" ]; then
			echo "File not found: $BACKUP_GPG_PATH"
			exit 1
		fi

		# Only the encrypted copy is kept: this is a dump of the live database,
		# and nothing needs the plaintext once the .gpg exists.
		rm -f "$BACKUP_SQL_PATH"

		echo "Database Backed Up: $BACKUP_GPG_PATH"
	fi

	################################################################################
	# redeploy app
	#
	# create-deployment builds the latest commit of the app's branch and rolls it
	# out; the app spec (env vars, size, branch) is left exactly as create.sh set
	# it. --wait returns once the deployment is active or has failed, and fails
	# with it, so set +e lets a failed rollout print what to do next instead of
	# silently aborting.

	echo "----------------------------------------"
	echo "Redeploying App..."

	DEPLOY_ARGS=(--wait)
	if [[ "$FORCE_REBUILD" -eq 1 ]]; then
		DEPLOY_ARGS+=(--force-rebuild)
	fi

	set +e
	doctl apps create-deployment "$APP_ID" "${DEPLOY_ARGS[@]}"
	DEPLOY_STATUS=$?
	set -e

	if [ "$DEPLOY_STATUS" -ne 0 ]; then
		echo "----------------------------------------"
		echo "Redeploy failed (exit $DEPLOY_STATUS)."
		echo "App Platform keeps serving the previous version. If the new build crashed on"
		echo "startup, a failed schema migration is the usual cause — recent run logs:"
		FAILED_DEPLOYMENT_ID=$(doctl apps list-deployments "$APP_ID" --format=ID --no-header | head -n 1)
		if [[ -n "$FAILED_DEPLOYMENT_ID" ]]; then
			doctl apps logs "$APP_ID" "$APP_NAME" --deployment "$FAILED_DEPLOYMENT_ID" --type=run --tail=50 || true
		fi
		if [[ -n "$BACKUP_GPG_PATH" ]]; then
			echo "Pre-redeploy backup: $BACKUP_GPG_PATH"
		fi
		exit 1
	fi

	APP_URL=$(doctl apps get "$APP_ID" --format=DefaultIngress --no-header)
	echo "App Redeployed"
	echo "App URL: $APP_URL"

	################################################################################

	exit 0
}
