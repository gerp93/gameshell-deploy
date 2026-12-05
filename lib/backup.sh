#!/usr/bin/env bash
################################################################################
# Shared by delete.sh and redeploy.sh: taking a backup of the database on a
# DigitalOcean droplet. Sourced, never run; defines functions only and knows no
# game. The caller picks the droplet, DB_NAME and where the backup goes; the
# steps here are the ones that were copy-pasted between the two scripts.
#
# Needs OPS_DIR, SSH_KEY_NAME_FLAG (empty means ask), DB_NAME and
# SSH_IDENTITY_TEMP="" (the caller's EXIT trap removes it) to be set.
################################################################################

################################################################################
# find the local ssh identity for the droplet
#
# gsd_do_resolve_ssh_identity SKIP_HINT
#   SKIP_HINT finishes the sentence "..., or <SKIP_HINT>." in the two messages
#   that tell the operator how to carry on without a backup.
# Sets SSH_KEY_NAME, SSH_KEY_ID, SSH_KEY_RESOLVED_NAME and SSH_IDENTITY (and
# SSH_IDENTITY_TEMP when only a public-key tempfile was needed). Exits on any
# problem.

gsd_do_resolve_ssh_identity() {
	local pub ident
	# Same name-resolution loop as create.sh/delete.sh: substring first, exact
	# name if more than one DigitalOcean key matches. Loops only when
	# SSH_KEY_NAME_FLAG is unset — --ssh-key is how the GUI drives this, and a
	# retry loop there would hang waiting on stdin that never comes.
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
				echo "Add this PC's public key to the droplet (and the DigitalOcean account), or $1."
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
		# matches, even though it prints "0" correctly — every grep -c here is
		# `|| true`'d so a zero count is reported, not treated as a
		# script-aborting error.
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

		# SSH_KEY_NAME matched more than one key as a substring (e.g. "foo"
		# also matching "foo-bar") — only proceed if exactly one match is the
		# exact name typed. Otherwise we'd pick an arbitrary ID (or mash
		# several together) and pin ssh to the wrong local identity.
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
		echo "Copy the private key here, or $1."
		exit 1
	fi

	# Pin ssh/scp to the local identity that matches this DigitalOcean public
	# key. ssh will otherwise try every key in the agent; with two similar
	# names that can exhaust MaxAuthTries before the one actually on the
	# droplet is offered. Prefer a matching ~/.ssh private key; if the private
	# key is only in the agent, a tempfile of the public key is enough for
	# OpenSSH to select it.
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
}

################################################################################
# dump the database on the droplet and bring it here
#
# gsd_do_fetch_dump DROPLET_IP EXTRA_DUMP_FLAGS FAILURE_HINT
#   EXTRA_DUMP_FLAGS is added to mariadb-dump (redeploy passes
#   --single-transaction because its database is live); FAILURE_HINT is the last
#   line printed when ssh fails. Needs SSH_IDENTITY, SSH_KEY_NAME and
#   BACKUP_SQL_PATH. DEFINER clauses are stripped at backup time: restoring a dump
#   with a stale DEFINER onto a fresh droplet (no matching MariaDB user) fails.

gsd_do_fetch_dump() {
	local droplet_ip="$1" dump_flags="$2" failure_hint="$3" ssh_status
	# BatchMode so a missing key fails immediately instead of hanging on a
	# password prompt the GUI has no TTY to answer. IdentitiesOnly so
	# ssh-agent cannot offer a different similarly-named key first.
	SSH_OPTS=(
		-o BatchMode=yes
		-o StrictHostKeyChecking=no
		-o IdentitiesOnly=yes
		-i "$SSH_IDENTITY"
	)
	set +e
	ssh "${SSH_OPTS[@]}" root@"$droplet_ip" "mariadb-dump ${dump_flags:+$dump_flags }--order-by-primary $DB_NAME | sed -e 's/DEFINER[ ]*=[ ]*[^*]*\*/\*/' > /root/backup.sql"
	ssh_status=$?
	set -e
	if [ "$ssh_status" -ne 0 ]; then
		echo "SSH to root@$droplet_ip failed (exit $ssh_status) with DigitalOcean key \"$SSH_KEY_NAME\"."
		echo "Use the same SSH key that was attached when the droplet was created."
		echo "$failure_hint"
		exit 1
	fi
	scp "${SSH_OPTS[@]}" root@"$droplet_ip":/root/backup.sql "$BACKUP_SQL_PATH" >/dev/null 2>&1
}

################################################################################
# check a dump before trusting it
#
# gsd_validate_dump FILE
# Each check catches a different failure mode (SSH hiccup, disk full, truncated
# transfer, wrong DB name, mid-dump crash); keep all five.

gsd_validate_dump() {
	local BACKUP_SQL_PATH="$1" BACKUP_SQL_SIZE BACKUP_SQL_LAST_LINE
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
}
