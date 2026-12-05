#!/usr/bin/env bash
# delete.sh, redeploy.sh and funnel.sh on the home-server (holocron) target.
# shellcheck source=lib.sh
# shellcheck disable=SC2034 # RUN_STDIN is read by run_script in lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

DEPLOYED=abc1234abc1234abc1234abc1234abc1234abcd
LATEST=fedcba9fedcba9fedcba9fedcba9fedcba9fedcb

# The game exists on the box: container, database and env file.
box_has_the_game() {
	on ssh '*echo container*' 0 'container\ndatabase\nenvfile\n'
}

################################################################################
# delete

test_delete_says_so_when_nothing_is_on_the_box() {
	setup_holocron
	on ssh '*echo container*' 0 ''
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Nothing to delete: no container, database or env file for my-game on the box."
	assert_remote_lacks 'DROP DATABASE IF EXISTS'
}

# KNOWN BUG, pinned as it is today: the box listing is piped through tr, so ssh's
# failure is lost and an unreachable box reads as "nothing to delete" with status
# 0 (the "Could not reach the box." branch never fires). When it is fixed, this
# should expect status 1 and that message.
test_delete_treats_an_unreachable_box_as_nothing_to_delete_today() {
	setup_holocron
	on ssh '*echo container*' 255
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Nothing to delete: no container, database or env file for my-game on the box."
	assert_remote_lacks 'DROP DATABASE IF EXISTS'
}

test_delete_without_backup_removes_everything() {
	setup_holocron
	box_has_the_game
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Skipping backup."
	assert_out_has "Deleted"
	assert_remote_order 'echo container' 'DROP DATABASE IF EXISTS'
	assert_remote_has 'sudo docker rm -f "$CONTAINER"'
	assert_remote_has 'sudo rm -f "$ENVF"'
	assert_no_unstubbed
	assert_no_leftovers
}

test_delete_skips_the_backup_when_there_is_no_database() {
	setup_holocron
	on ssh '*echo container*' 0 'container\nenvfile\n'
	run_script delete.sh "$APP"
	assert_rc 0
	assert_out_has "No database for my-game in the shared MariaDB, nothing to back up."
	assert_remote_has 'DROP DATABASE IF EXISTS'
}

test_delete_backs_up_through_gpg_before_removing_anything() {
	need gpg
	setup_holocron
	box_has_the_game
	make_dump good
	on ssh '*sudo cat "$DUMP"*' 0 "@$T/dump.sql"
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script delete.sh "$APP" --backup=yes
	assert_rc 0
	assert_remote_has "LIVE='0'"
	assert_remote_order 'FLAGS=' 'sudo cat "$DUMP"' 'DROP DATABASE IF EXISTS'
	local gpgfile
	gpgfile=$(ls "$OPS"/games/$APP/backups/*_backup_my-game.sql.gpg)
	assert_eq "$(gpg --batch --pinentry-mode loopback --passphrase pw -d "$gpgfile" 2>/dev/null | tail -n 1)" "-- Dump completed on 2026-12-05 10:00:00"
	assert_eq "$(ls "$OPS"/games/$APP/backups/*.sql 2>/dev/null)" "" "no plaintext written on this machine"
}

test_delete_removes_nothing_when_the_dump_check_on_the_box_fails() {
	setup_holocron
	box_has_the_game
	on ssh '*Dump checked on the box*' 1
	run_script delete.sh "$APP" --backup=yes
	assert_rc 1
	assert_out_has "Backup failed; nothing was deleted."
	assert_remote_lacks 'DROP DATABASE IF EXISTS'
}

test_delete_removes_nothing_when_the_downloaded_dump_is_incomplete() {
	need gpg
	setup_holocron
	box_has_the_game
	make_dump badtail
	on ssh '*sudo cat "$DUMP"*' 0 "@$T/dump.sql"
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script delete.sh "$APP" --backup=yes
	assert_rc 1
	assert_out_has "the encrypted file does not decrypt to a complete dump"
	assert_out_has "Backup failed; nothing was deleted."
	assert_remote_lacks 'DROP DATABASE IF EXISTS'
	assert_eq "$(ls "$OPS"/games/$APP/backups/ 2>/dev/null)" "" "the bad backup file is removed"
}

test_delete_takes_the_game_off_funnel_first() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	box_has_the_game
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_remote_order 'tailscale funnel status' 'DROP DATABASE IF EXISTS'
	assert_remote_has 'FP="8443"'
}

################################################################################
# redeploy

check_line() { printf 'REDEPLOY_CHECK\t%s\t%s\t%s\t%s\t%s\t%s' "$@"; }

# The game runs the commit $DEPLOYED and the branch is at $LATEST.
game_is_deployed() {
	on ssh '*{{index .Config.Labels*' 0 "$DEPLOYED\n"
	on git '-C / ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 "$LATEST\trefs/heads/main\n"
	on git '-C * fetch -q *' 0
	on git '-C * rev-list --count *' 0 '3\n'
	on git '-C * rev-parse new-head' 0 "$LATEST\n"
	on git '-C * diff -U0 --no-color *' 0 ''
}

test_redeploy_check_reports_no_app_when_the_container_is_missing() {
	setup_holocron
	on ssh '*{{index .Config.Labels*' 0 ''
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t')"
}

test_redeploy_check_reports_behind_current_and_unknown() {
	setup_holocron
	game_is_deployed
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line behind "$DEPLOYED" "$LATEST" 3 main "")"

	on git '-C / ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 "$DEPLOYED\trefs/heads/main\n"
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line current "$DEPLOYED" "$DEPLOYED" "" main "")"

	on git '-C / ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 ''
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line unknown "$DEPLOYED" "" "" main "could not read branch main")"
	assert_remote_lacks 'docker build'
}

test_redeploy_needs_the_game_on_the_box() {
	setup_holocron
	on ssh '*{{index .Config.Labels*' 0 ''
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "App not found on the box: my-game. Nothing to redeploy."
}

test_redeploy_rebuilds_and_restarts_in_order() {
	setup_holocron
	game_is_deployed
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Deployed abc1234 -> latest fedcba9"
	assert_out_has "No destructive SQL added since the deployed commit."
	assert_out_has "Skipping backup."
	assert_out_has "App Redeployed"
	assert_remote_order 'Box OK: Docker up' 'docker build' 'docker run -d --name "$CONTAINER"'
	assert_remote_has "NOCACHE=''"
	assert_remote_lacks 'PW=$(python3'
	assert_no_unstubbed
	assert_no_leftovers
}

test_force_rebuild_skips_the_build_cache() {
	setup_holocron
	game_is_deployed
	run_script redeploy.sh "$APP" --backup=no --force-rebuild
	assert_rc 0
	assert_remote_has "NOCACHE='--no-cache'"
}

test_redeploy_takes_a_live_snapshot_backup() {
	need gpg
	setup_holocron
	game_is_deployed
	make_dump good
	on ssh '*sudo cat "$DUMP"*' 0 "@$T/dump.sql"
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script redeploy.sh "$APP" --backup=yes
	assert_rc 0
	assert_remote_has "LIVE='1'"
	assert_remote_order 'sudo cat "$DUMP"' 'docker build'
	[[ -n "$(ls "$OPS"/games/$APP/backups/*.sql.gpg 2>/dev/null)" ]] || fail "no encrypted backup written"
}

test_a_failed_backup_stops_the_redeploy() {
	setup_holocron
	game_is_deployed
	on ssh '*Dump checked on the box*' 1
	run_script redeploy.sh "$APP" --backup=yes
	assert_rc 1
	assert_out_has "Backup failed. Nothing was deployed."
	assert_remote_lacks 'docker build'
}

test_destructive_sql_needs_confirmation() {
	setup_holocron
	game_is_deployed
	on git '-C * diff -U0 --no-color *' 0 "@$TESTS_DIR/fixtures/sql-diff.txt"
	echo n >"$T/answer"
	RUN_STDIN="$T/answer"
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "The new commits add SQL that removes or rewrites data/columns"
	assert_out_has "  sql/002.sql: TRUNCATE TABLE sessions;"
	assert_out_has "Aborted. Nothing was deployed."
	assert_remote_lacks 'docker build'

	RUN_STDIN=""
	run_script redeploy.sh "$APP" --backup=no --yes
	assert_rc 0
	assert_out_has "Auto-confirming (--yes)"
	assert_remote_has 'docker build'
}

test_a_failed_build_leaves_the_running_game_alone() {
	setup_holocron
	game_is_deployed
	on ssh '*docker build*' 1
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "The build failed. The previous container is still running untouched."
	assert_remote_lacks 'docker run -d'
}

test_a_new_version_that_does_not_start_puts_the_previous_image_back() {
	setup_holocron
	game_is_deployed
	on ssh '*docker run -d --name "$CONTAINER"*:previous*' 0 'Previous version is running again.\n'
	on ssh '*Game answers*' 13
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "The new version did not start; putting the previous image back..."
	assert_out_has "Redeploy failed."
	assert_remote_has 'sudo docker tag "$IMAGE:previous" "$IMAGE:latest"'
	assert_out_lacks "App Redeployed"
}

test_redeploy_looks_at_the_upstream_for_a_fork() {
	setup_holocron 'GIT_UPSTREAM=upstream-owner/my-game'
	game_is_deployed
	on git '-C / ls-remote https://github.com/upstream-owner/my-game.git refs/heads/main' 0 "$LATEST\trefs/heads/main\n"
	run_script redeploy.sh "$APP" --check
	assert_called 'git -C / ls-remote https://github.com/upstream-owner/my-game.git refs/heads/main'
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line behind "$DEPLOYED" "$LATEST" 3 main "")"
}

################################################################################
# funnel

test_funnel_usage_errors() {
	setup_holocron
	run_script funnel.sh "$APP"
	assert_rc 1
	assert_out_has "Usage: ./funnel.sh APP_NAME on|off|status|info"
	run_script funnel.sh "$APP" on --nope
	assert_out_has "Unknown option: --nope"
	run_script funnel.sh
	assert_out_has "Usage: ./funnel.sh APP_NAME on|off|status|info"
}

test_funnel_refuses_games_that_are_not_on_the_home_server() {
	write_conf
	run_script funnel.sh "$APP" status
	assert_rc 1
	assert_out_has "my-game is not a holocron game"
	assert_not_called 'ssh *'
}

test_funnel_checks_the_allowlist_and_config_first() {
	run_script funnel.sh "$APP" status
	assert_out_has "Config not found"
	setup_holocron
	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=other" "HOLOCRON_SSH_TARGET=user@box.example")
	run_script funnel.sh "$APP" status
	assert_rc 1
	assert_out_has "is not on the allowed-apps list"
	assert_not_called 'ssh *'
}

test_info_prints_the_one_machine_readable_line() {
	setup_holocron
	on ssh '*HOLOCRON_INFO*' 0 'HOLOCRON_INFO\trunning\tyes\t2026-12-05T10:00:00Z\tno\t\r\n'
	run_script funnel.sh "$APP" info
	assert_rc 0
	assert_eq "$OUT" "$(printf 'HOLOCRON_INFO\trunning\tyes\t2026-12-05T10:00:00Z\tno\t')" "carriage return stripped"
}

test_funnel_on_needs_a_configured_port() {
	setup_holocron
	run_script funnel.sh "$APP" on --yes
	assert_rc 1
	assert_out_has "Set HOLOCRON_FUNNEL_PORT (443, 8443 or 10000) in games/$APP/deploy.conf first."
	assert_not_called 'ssh *'
}

test_funnel_allows_one_game_per_port() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	mkdir -p "$OPS/games/other-game"
	printf 'TARGET=holocron\nHOLOCRON_FUNNEL_PORT="8443"\n' >"$OPS/games/other-game/deploy.conf"
	run_script funnel.sh "$APP" on --yes
	assert_rc 1
	assert_out_has "Funnel port 8443 is also set for other-game. One game per port."
	assert_not_called 'ssh *'

	# A game on a different port, or on DigitalOcean, does not clash.
	printf 'TARGET=holocron\nHOLOCRON_FUNNEL_PORT=443\n' >"$OPS/games/other-game/deploy.conf"
	run_script funnel.sh "$APP" on --yes
	assert_rc 0
	printf 'TARGET=digitalocean\nHOLOCRON_FUNNEL_PORT=8443\n' >"$OPS/games/other-game/deploy.conf"
	run_script funnel.sh "$APP" on --yes
	assert_rc 0
}

test_funnel_on_asks_first_and_then_publishes_the_port() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	echo n >"$T/answer"
	RUN_STDIN="$T/answer"
	run_script funnel.sh "$APP" on
	assert_rc 1
	assert_out_has "This puts my-game on the public internet through Tailscale Funnel (https, port 8443) for anyone with the link."
	assert_out_has "Not exposed."
	assert_not_called 'ssh *'

	echo y >"$T/answer"
	run_script funnel.sh "$APP" on
	assert_rc 0
	assert_remote_has 'FP="8443"'
	assert_remote_has 'sudo tailscale funnel --bg --https="$FP" "http://127.0.0.1:$HP"'
	assert_remote_has 'HP=12016'
}

test_funnel_on_needs_the_game_running() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	on ssh '*is not running; create it first*' 30
	run_script funnel.sh "$APP" on --yes
	assert_rc 30
}

test_funnel_off_and_status() {
	setup_holocron 'HOLOCRON_FUNNEL_PORT=8443'
	run_script funnel.sh "$APP" off
	assert_rc 0
	assert_remote_has 'sudo tailscale funnel --https="$FP" off'
	run_script funnel.sh "$APP" status
	assert_rc 0
	assert_remote_has 'sudo tailscale funnel status'
	assert_remote_has 'Ports used by games on this box:'
}

test_funnel_off_needs_a_configured_port() {
	setup_holocron
	run_script funnel.sh "$APP" off
	assert_rc 1
	assert_out_has "Set HOLOCRON_FUNNEL_PORT in games/$APP/deploy.conf first."
}

run_tests
