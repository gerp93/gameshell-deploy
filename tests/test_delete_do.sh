#!/usr/bin/env bash
# delete.sh on the Digital Ocean target: what it removes, and the backup it takes
# first (including each check that stops a bad backup from being trusted).
# shellcheck source=lib.sh
# shellcheck disable=SC2034 # RUN_STDIN is read by run_script in lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# The droplet and app both exist; the SSH key is on this machine.
setup_delete() {
	write_conf
	stub_do_happy
	on doctl 'compute droplet list --format=ID,Name --no-header' 0 '555 my-game-database\n'
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 'app-77 my-game\n'
}

test_args_config_and_allowlist_are_checked_first() {
	run_script delete.sh
	assert_rc 1
	assert_out_has "Usage: ./delete.sh APP_NAME"

	run_script delete.sh "$APP" --nope
	assert_out_has "Unknown option: --nope"

	run_script delete.sh "$APP"
	assert_out_has "Config not found"

	write_conf
	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=other")
	run_script delete.sh "$APP"
	assert_out_has "is not on the allowed-apps list"

	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=$APP")
	sed -i '/^DB_NAME=/d' "$OPS/games/$APP/deploy.conf"
	run_script delete.sh "$APP"
	assert_out_has "deploy.conf must set DB_NAME"
}

test_unknown_target_is_refused() {
	write_conf 'TARGET=mars'
	run_script delete.sh "$APP"
	assert_rc 1
	assert_out_has "Unknown TARGET in $OPS/games/$APP/deploy.conf: mars"
}

test_without_backup_it_deletes_the_droplet_then_the_app() {
	setup_delete
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Backup database? n (from --backup)"
	assert_out_has "Droplet Deleted"
	assert_out_has "App Deleted"
	assert_order \
		'doctl compute droplet list --format=ID,Name --no-header' \
		'doctl compute droplet delete 555 --force' \
		'doctl apps list --format=ID,Spec.Name --no-header' \
		'doctl apps delete app-77 --force'
	assert_not_called 'ssh *'
	assert_not_called 'scp *'
	assert_no_unstubbed
}

test_a_missing_droplet_and_app_are_reported_not_fatal() {
	setup_delete
	on doctl 'compute droplet list --format=ID,Name --no-header' 0 ''
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 ''
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Droplet ID not found"
	assert_out_has "App ID not found"
	assert_not_called 'doctl compute droplet delete*'
	assert_not_called 'doctl apps delete*'
}

test_the_backup_answer_is_read_from_stdin_when_no_flag_is_given() {
	setup_delete
	echo n >"$T/answer"
	RUN_STDIN="$T/answer"
	run_script delete.sh "$APP"
	assert_rc 0
	assert_called 'doctl compute droplet delete 555 --force'
}

test_a_good_backup_is_taken_encrypted_and_only_then_the_droplet_is_deleted() {
	need gpg
	setup_delete
	stub_droplet_backup good
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 0
	assert_out_has "Database Backed Up"
	assert_order \
		'doctl compute ssh-key get 123 --format=PublicKey --no-header' \
		'ssh -o BatchMode=yes -o StrictHostKeyChecking=no -o IdentitiesOnly=yes -i * root@203.0.113.7 mariadb-dump --order-by-primary my_game*' \
		'scp -o BatchMode=yes * root@203.0.113.7:/root/backup.sql *' \
		'doctl compute droplet delete 555 --force' \
		'doctl apps delete app-77 --force'
	local gpgfile
	gpgfile=$(ls "$OPS"/games/$APP/backups/*_backup_my-game.sql.gpg)
	[[ -s "$gpgfile" ]] || fail "no encrypted backup written"
	local plain
	plain=$(gpg --batch --pinentry-mode loopback --passphrase pw -d "$gpgfile" 2>/dev/null | tail -n 1)
	assert_eq "${plain:0:20}" "-- Dump completed on" "the .gpg decrypts to the dump"
	assert_no_leftovers
}

# Today delete.sh keeps the decrypted dump next to the .gpg (redeploy.sh removes
# it). If that changes, update this test.
test_the_decrypted_dump_is_left_behind_by_delete() {
	need gpg
	setup_delete
	stub_droplet_backup good
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 0
	[[ -n "$(ls "$OPS"/games/$APP/backups/*_backup_my-game.sql 2>/dev/null)" ]] || fail "expected the plaintext dump to remain"
}

test_a_matching_private_key_in_ssh_dir_is_used_as_the_identity() {
	need gpg
	setup_delete
	stub_droplet_backup good
	: >"$HOME/.ssh/id_test" # the private half of the public key the stub reports
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 0
	assert_out_has "Using SSH identity $HOME/.ssh/id_test"
	assert_called "ssh * -i $HOME/.ssh/id_test root@203.0.113.7 mariadb-dump*"
}

# Each backup check must stop the delete before anything is removed.
assert_backup_rejected() { # message
	assert_rc 1
	assert_out_has "$1"
	assert_not_called 'doctl compute droplet delete*'
	assert_not_called 'doctl apps delete*'
}

test_a_backup_file_that_never_arrived_stops_the_delete() {
	setup_delete
	stub_droplet_backup none
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "Backup failed: backup file not found"
}

test_an_empty_backup_stops_the_delete() {
	setup_delete
	stub_droplet_backup empty
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "Backup failed: backup file is empty"
}

test_a_stale_backup_file_stops_the_delete() {
	setup_delete
	stub_droplet_backup good copyold
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "Backup failed: backup file is older than 1 minute"
}

test_a_tiny_backup_stops_the_delete() {
	setup_delete
	stub_droplet_backup small
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "Backup failed: backup file is too small"
}

test_a_truncated_dump_stops_the_delete() {
	setup_delete
	stub_droplet_backup badtail
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "Backup failed: backup file does not appear to be valid"
}

test_an_ssh_failure_stops_the_delete_with_advice() {
	setup_delete
	stub_droplet_backup good
	on ssh '*root@203.0.113.7 mariadb-dump*' 255
	run_script delete.sh "$APP" --backup=yes --ssh-key=mykey
	assert_backup_rejected "SSH to root@203.0.113.7 failed (exit 255)"
	assert_out_has "skip the backup to tear it down"
	assert_no_leftovers
}

test_a_key_that_is_not_on_this_machine_stops_the_delete() {
	setup_delete
	stub_droplet_backup good
	run_script delete.sh "$APP" --backup=yes --ssh-key=other
	assert_backup_rejected 'DigitalOcean SSH key "other" is not on this machine'
}

test_ssh_key_name_resolution_matches_create() {
	setup_delete
	stub_droplet_backup good
	run_script delete.sh "$APP" --backup=yes --ssh-key=ghost
	assert_rc 1
	assert_out_has "SSH Key ID not found"
	on doctl 'compute ssh-key list --format=ID,Name --no-header' 0 '123 mykey\n456 mykey-2\n'
	run_script delete.sh "$APP" --backup=yes --ssh-key=my
	assert_out_has "Be more specific with --ssh-key."
}

run_tests
