#!/usr/bin/env bash
# create.sh on the home-server (holocron) target: what it asks the box to do and
# in what order, how secrets travel, and the rollback when a step fails.
# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

deploy() { run_script create.sh "$APP" "$@"; }

test_tiers_and_regions_listing_is_a_noop_here() {
	setup_holocron
	deploy --list-tiers
	assert_rc 0
	assert_eq "$OUT" "" "nothing to list"
	assert_not_called 'ssh *'
}

test_a_fresh_game_is_created_built_and_started_in_order() {
	setup_holocron
	deploy
	assert_rc 0
	assert_out_has "Deploying Branch: main (default branch of owner/my-game)"
	assert_out_has "No *.gpg backup found in: $OPS/games/$APP/backups (creating fresh database)"
	assert_out_has "Database Created (app will initialize schema on startup)"
	assert_out_has "Container: game_my-game, on the box at 127.0.0.1:12016"
	assert_out_has "Not public. Set HOLOCRON_FUNNEL_PORT in deploy.conf"
	assert_remote_order \
		'Box OK: Docker up' \
		'already has an env file on the box' \
		'ss -ltn' \
		'PW=$(python3' \
		'docker build' \
		'docker run -d --name "$CONTAINER"'
	assert_called 'git -C / ls-remote --symref https://github.com/owner/my-game.git HEAD'
	assert_no_unstubbed
	assert_no_leftovers
}

test_the_box_is_told_the_validated_settings_and_not_secrets() {
	setup_holocron 'HOLOCRON_BIND=0.0.0.0' 'HOLOCRON_CPUS=2' 'HOLOCRON_MEMORY=1g' 'GIT_BRANCH=main'
	on git 'ls-remote --exit-code*' 0
	on git '-C / ls-remote --exit-code --heads *' 0
	deploy
	assert_rc 0
	assert_remote_has 'APP=my-game'
	assert_remote_has 'DB=my_game'
	assert_remote_has 'PREFIX=MY_GAME'
	assert_remote_has 'HP=12016'
	assert_remote_has 'BIND=0.0.0.0'
	assert_remote_has 'CPUS=2'
	assert_remote_has 'MEM=1g'
	assert_remote_has 'CONTAINER=game_my-game'
	assert_remote_has 'IMAGE=holocron-game/my-game'
	assert_remote_has 'REPO_URL=https://github.com/owner/my-game.git'
	assert_remote_has 'BRANCH=main'
	assert_remote_has '--cap-drop ALL --security-opt no-new-privileges'
	assert_out_has "Container: game_my-game, on the box at 0.0.0.0:12016"
}

test_extra_env_values_travel_on_stdin_never_in_arguments_or_scripts() {
	setup_holocron 'EXTRA_ENV_VARS="+YT_KEY PLAIN"'
	RUN_ENV+=('MY_GAME_YT_KEY=s3cret-one' 'PLAIN=s3cret-two')
	deploy
	assert_rc 0
	assert_out_has "  extra env: MY_GAME_YT_KEY"
	assert_out_has "  extra env: PLAIN"
	assert_out_lacks "s3cret"
	local envcall
	envcall=$(stdin_with 'MY_GAME_YT_KEY=s3cret-one')
	[[ -n "$envcall" ]] || fail "the extra env lines never reached the box over stdin"
	assert_file_has "$envcall" "PLAIN=s3cret-two"
	if grep -rqF s3cret "$STUB_LOG" "$STUB_DIR/scripts"; then fail "a secret appeared in a command line or remote script"; fi
	assert_remote_lacks "dbpass"
}

test_the_database_password_is_generated_on_the_box() {
	setup_holocron
	deploy
	assert_remote_has 'secrets.token_hex(24)'
	assert_remote_has 'IDENTIFIED BY'
	assert_out_lacks "password"
}

test_extra_env_values_can_come_from_a_yaml_file() {
	setup_holocron 'EXTRA_ENV_VARS=+YT_KEY'
	printf '  - key: MY_GAME_YT_KEY\n    scope: RUN_AND_BUILD_TIME\n    value: "a \\"quoted\\" \\\\ value"\n' >"$T/extra.yaml"
	RUN_ENV+=("EXTRA_ENV_YAML_FILE=$T/extra.yaml")
	deploy
	assert_rc 0
	local envcall
	envcall=$(stdin_with 'MY_GAME_YT_KEY=')
	[[ -n "$envcall" ]] || fail "no env lines sent"
	assert_file_has "$envcall" 'MY_GAME_YT_KEY=a "quoted" \ value'
}

test_missing_or_bad_extra_env_stops_before_the_box_is_touched() {
	setup_holocron 'EXTRA_ENV_VARS=+YT_KEY'
	deploy
	assert_rc 1
	assert_out_has "Environment variable not found: MY_GAME_YT_KEY"
	RUN_ENV+=("MY_GAME_YT_KEY=a"$'\n'"b")
	deploy
	assert_out_has "contains a newline"
	assert_not_called 'ssh *'
}

test_ignored_digitalocean_flags_are_mentioned() {
	setup_holocron
	deploy --tier=2 --ssh-key=mykey --region=sfo3
	assert_rc 0
	assert_out_has "Note: --tier/--ssh-key/--region are DigitalOcean options and are ignored for the holocron target."
}

test_an_unready_box_stops_everything() {
	setup_holocron
	on ssh '*Box OK*' 10
	deploy
	assert_rc 1
	assert_out_has "The box is not ready (see above)."
	assert_remote_lacks 'docker build'
}

test_a_game_that_already_exists_on_the_box_is_not_overwritten() {
	setup_holocron
	on ssh '*already has an env file on the box*' 20
	deploy
	assert_rc 1
	assert_out_has "Not creating: see above."
	assert_remote_lacks 'PW=$(python3'
}

test_a_taken_port_stops_the_create() {
	setup_holocron
	on ssh '*ss -ltn*' 12
	deploy
	assert_rc 1
	assert_out_has "HOLOCRON_HOST_PORT is taken."
	assert_remote_lacks 'PW=$(python3'
}

test_the_branch_is_validated_against_the_remote() {
	setup_holocron 'GIT_BRANCH=nope'
	on git '-C / ls-remote --exit-code --heads *' 2
	deploy
	assert_rc 1
	assert_out_has "Branch not found in owner/my-game: nope"
	assert_remote_lacks 'PW=$(python3'
}

test_fork_sync_pushes_upstream_commits_with_yes() {
	setup_holocron 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'fetch -q https://github.com/*' 0
	on git 'log origin-head..upstream-head --oneline' 0 'abc1234 new commit\n'
	on git 'push https://github.com/owner/my-game.git upstream-head:main' 0
	deploy --yes
	assert_rc 0
	assert_out_has "Fork Synced"
	assert_order 'git push https://github.com/owner/my-game.git upstream-head:main' 'ssh *'
}

test_a_backup_is_verified_then_streamed_into_the_database() {
	need gpg
	setup_holocron
	make_backup 20260101000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	deploy
	assert_rc 0
	assert_out_has "Checking backup 20260101000000_backup_my-game.sql.gpg..."
	assert_out_has "Backup OK"
	assert_out_has "Database Restored"
	local restore
	restore=$(stdin_with '-- Dump completed on')
	[[ -n "$restore" ]] || fail "the decrypted dump never reached the box"
	assert_eq "$(tail -n 1 "$restore")" "-- Dump completed on 2026-12-05 10:00:00" "the whole dump was piped in"
	assert_eq "$(ls "$OPS"/games/$APP/backups/*.sql 2>/dev/null)" "" "no plaintext written on this machine"
	assert_remote_order 'PW=$(python3' 'msql "$DB"' 'docker build'
}

test_a_backup_that_is_not_a_complete_dump_stops_before_the_box_changes() {
	need gpg
	setup_holocron
	make_backup 20260101000000_backup_my-game badtail
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	deploy
	assert_rc 1
	assert_out_has "Backup does not decrypt to a complete dump"
	assert_remote_lacks 'PW=$(python3'
}

# Everything created on the box is removed again when a later step fails.
assert_rolled_back() { # message
	assert_rc 1
	assert_out_has "$1"
	assert_remote_has 'DROP DATABASE IF EXISTS'
}

test_a_failed_database_setup_is_rolled_back() {
	setup_holocron
	on ssh '*PW=$(python3*' 1
	deploy
	assert_rolled_back "Creating the database failed; rolled back."
}

test_a_failed_restore_is_rolled_back() {
	need gpg
	setup_holocron
	make_backup 20260101000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	on ssh '*msql "$DB"*' 1
	deploy
	assert_rolled_back "Restoring the backup failed; rolled back"
}

test_a_failed_build_is_rolled_back() {
	setup_holocron
	on ssh '*docker build*' 1
	deploy
	assert_rolled_back "Building the game failed; rolled back."
	assert_remote_lacks 'docker run -d'
}

test_a_game_that_does_not_start_is_rolled_back() {
	setup_holocron
	on ssh '*docker run -d --name "$CONTAINER"*' 13
	deploy
	assert_rolled_back "The game did not start; rolled back."
}

test_the_funnel_hint_depends_on_the_configured_port() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	deploy
	assert_out_has "Not public yet. To expose it on the internet (Tailscale Funnel, port 8443): ./funnel.sh my-game on"
	assert_not_called 'ssh *tailscale*'
}

run_tests
