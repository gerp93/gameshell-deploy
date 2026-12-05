#!/usr/bin/env bash
# redeploy.sh on the Digital Ocean target: the --check report the GUI parses, the
# destructive-SQL warning, the live backup and the rollout.
# shellcheck source=lib.sh
# shellcheck disable=SC2034 # RUN_STDIN is read by run_script in lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

DEPLOYED=abc1234abc1234abc1234abc1234abc1234abcd
LATEST=fedcba9fedcba9fedcba9fedcba9fedcba9fedcb

# An existing app deployed at $DEPLOYED, with $LATEST on the branch.
setup_redeploy() {
	write_conf "$@"
	stub_do_happy
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 'app-77 my-game\n'
	on doctl 'apps get app-77 -o json' 0 "@$TESTS_DIR/fixtures/app-get.json"
	on doctl 'apps get app-77 --format=DefaultIngress --no-header' 0 'https://my-game.ondigitalocean.app\n'
	on doctl 'apps create-deployment app-77 *' 0
	on git 'ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 "$LATEST\trefs/heads/main\n"
	on git '-C * fetch -q *' 0
	on git '-C * rev-list --count *' 0 '3\n'
	on git '-C * rev-parse new-head' 0 "$LATEST\n"
	on git '-C * diff -U0 --no-color *' 0 '' # no SQL changes unless a test says so
}

check_line() { printf 'REDEPLOY_CHECK\t%s\t%s\t%s\t%s\t%s\t%s' "$@"; }

test_args_config_and_allowlist_are_checked_first() {
	run_script redeploy.sh
	assert_rc 1
	assert_out_has "Usage: ./redeploy.sh APP_NAME"
	run_script redeploy.sh "$APP" --nope
	assert_out_has "Unknown option: --nope"
	run_script redeploy.sh "$APP"
	assert_out_has "Config not found"
	write_conf
	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=other")
	run_script redeploy.sh "$APP"
	assert_rc 1
	assert_out_has "is not on the allowed-apps list"
	assert_not_called 'doctl *' # refused before any remote check
}

test_unknown_target_is_refused() {
	write_conf 'TARGET=mars'
	run_script redeploy.sh "$APP"
	assert_rc 1
	assert_out_has "Unknown TARGET in $OPS/games/$APP/deploy.conf: mars"
}

test_check_reports_no_app_when_nothing_is_deployed() {
	setup_redeploy
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 ''
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t')"
}

test_check_reports_current_when_the_branch_head_is_what_is_deployed() {
	setup_redeploy
	on git 'ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 "$DEPLOYED\trefs/heads/main\n"
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line current "$DEPLOYED" "$DEPLOYED" "" main "")"
	assert_not_called 'doctl apps create-deployment*'
	assert_not_called 'doctl compute*'
}

test_check_reports_behind_with_a_commit_count() {
	setup_redeploy
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line behind "$DEPLOYED" "$LATEST" 3 main "")"
	assert_out_lacks "REDEPLOY_CHECK_SQL"
}

test_check_is_current_when_nothing_new_sits_on_top_of_the_deployed_commit() {
	setup_redeploy
	on git '-C * rev-list --count *' 0 '0\n'
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line current "$DEPLOYED" "$LATEST" 0 main "")"
}

test_check_lists_destructive_sql_added_by_the_new_commits() {
	setup_redeploy
	on git '-C * diff -U0 --no-color *' 0 "@$TESTS_DIR/fixtures/sql-diff.txt"
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	local sql
	sql=$(grep '^REDEPLOY_CHECK_SQL' <<<"$OUT")
	assert_eq "$sql" "$(printf 'REDEPLOY_CHECK_SQL\tsql/002.sql: ALTER TABLE scores DROP COLUMN legacy;\nREDEPLOY_CHECK_SQL\tsql/002.sql: TRUNCATE TABLE sessions;\nREDEPLOY_CHECK_SQL\tsql/002.sql:   UPDATE users SET flag = 1;\nREDEPLOY_CHECK_SQL\tsql/002.sql: ALTER TABLE users MODIFY name VARCHAR(80);')" \
		"destructive lines only: comments and CREATE ... IF NOT EXISTS are ignored"
}

test_check_says_unknown_when_the_deployed_commit_cannot_be_read() {
	setup_redeploy
	on doctl 'apps get app-77 -o json' 0 '{}'
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line unknown "" "$LATEST" "" main "could not read the deployed commit from DigitalOcean")"
}

test_check_says_unknown_when_the_branch_cannot_be_read() {
	setup_redeploy
	on git 'ls-remote https://github.com/owner/my-game.git refs/heads/main' 0 ''
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line unknown "$DEPLOYED" "" "" main "could not read branch main from owner/my-game.git")"
}

test_check_says_behind_when_the_commits_cannot_be_compared() {
	setup_redeploy
	on git '-C * fetch -q *' 1
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line behind "$DEPLOYED" "$LATEST" "" main "could not compare the commits, so SQL changes were not checked")"
}

test_check_looks_at_the_upstream_for_a_fork() {
	setup_redeploy 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'ls-remote https://github.com/upstream-owner/my-game.git refs/heads/main' 0 "$LATEST\trefs/heads/main\n"
	run_script redeploy.sh "$APP" --check
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(check_line behind "$DEPLOYED" "$LATEST" 3 main "")"
	assert_called 'git ls-remote https://github.com/upstream-owner/my-game.git refs/heads/main'
}

test_redeploy_needs_an_existing_app() {
	setup_redeploy
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 ''
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "App not found: $APP"
	assert_out_has "Use ./create.sh $APP to deploy it first."
	assert_not_called 'doctl apps create-deployment*'
}

test_a_missing_branch_is_reported() {
	setup_redeploy 'GIT_BRANCH=nope'
	on git 'ls-remote --exit-code --heads *' 2
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "Branch not found in owner/my-game: nope"
	assert_not_called 'doctl apps create-deployment*'
}

test_redeploy_without_backup_builds_the_latest_commit() {
	setup_redeploy
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Skipping backup."
	assert_out_has "No destructive SQL added since the deployed commit."
	assert_out_has "App Redeployed"
	assert_out_has "App URL: https://my-game.ondigitalocean.app"
	assert_called 'doctl apps create-deployment app-77 --wait'
	assert_not_called 'ssh *'
	assert_no_unstubbed
	assert_no_leftovers
}

test_force_rebuild_is_passed_through() {
	setup_redeploy
	run_script redeploy.sh "$APP" --backup=no --force-rebuild
	assert_called 'doctl apps create-deployment app-77 --wait --force-rebuild'
}

test_redeploy_says_so_when_the_deployed_commit_is_already_the_latest() {
	setup_redeploy
	on git '-C * rev-parse new-head' 0 "$DEPLOYED\n"
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "is already the latest on main; no new SQL."
}

test_the_sql_check_is_skipped_when_commits_cannot_be_fetched() {
	setup_redeploy
	on git '-C * fetch -q *' 1
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "skipping SQL check."
}

test_destructive_sql_stops_the_redeploy_unless_confirmed() {
	setup_redeploy
	on git '-C * diff -U0 --no-color *' 0 "@$TESTS_DIR/fixtures/sql-diff.txt"

	echo n >"$T/answer"
	RUN_STDIN="$T/answer"
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 1 "declined at the prompt"
	assert_out_has "The new commits add SQL that removes or rewrites data/columns"
	assert_out_has "  sql/002.sql: TRUNCATE TABLE sessions;"
	assert_out_has "Aborted. Nothing was deployed."
	assert_not_called 'doctl apps create-deployment*'

	echo y >"$T/answer"
	run_script redeploy.sh "$APP" --backup=no
	assert_rc 0 "confirmed at the prompt"
	assert_called 'doctl apps create-deployment app-77 --wait'
	RUN_STDIN=""

	run_script redeploy.sh "$APP" --backup=no --yes
	assert_rc 0 "--yes confirms"
	assert_out_has "Auto-confirming (--yes)"
}

test_a_live_backup_uses_a_snapshot_and_keeps_only_the_encrypted_copy() {
	need gpg
	setup_redeploy
	stub_droplet_backup good
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	run_script redeploy.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 0
	assert_out_has "Database Backed Up:"
	assert_order \
		'doctl compute droplet list --format=ID,Name --no-header' \
		'ssh -o BatchMode=yes -o StrictHostKeyChecking=no -o IdentitiesOnly=yes -i * root@203.0.113.7 mariadb-dump --single-transaction --order-by-primary my_game*' \
		'scp *' \
		'doctl apps create-deployment app-77 --wait'
	[[ -n "$(ls "$OPS"/games/$APP/backups/*.sql.gpg 2>/dev/null)" ]] || fail "no encrypted backup written"
	assert_eq "$(ls "$OPS"/games/$APP/backups/*.sql 2>/dev/null)" "" "plaintext dump removed"
	assert_no_leftovers
}

test_a_bad_backup_stops_the_redeploy() {
	setup_redeploy
	stub_droplet_backup badtail
	run_script redeploy.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 1
	assert_out_has "Backup failed: backup file does not appear to be valid"
	assert_not_called 'doctl apps create-deployment*'
}

test_an_ssh_failure_stops_the_redeploy_with_advice() {
	setup_redeploy
	stub_droplet_backup good
	on ssh '*root@203.0.113.7 mariadb-dump*' 255
	run_script redeploy.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 1
	assert_out_has "Nothing was deployed. Re-run with --backup=no"
	assert_not_called 'doctl apps create-deployment*'
}

test_backup_needs_the_droplet() {
	setup_redeploy
	on doctl 'compute droplet list --format=ID,Name --no-header' 0 ''
	run_script redeploy.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 1
	assert_out_has "Droplet not found: my-game-database"
	assert_out_has "Re-run with --backup=no"
}

test_a_failed_rollout_prints_logs_and_the_backup_location() {
	need gpg
	setup_redeploy
	stub_droplet_backup good
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	on doctl 'apps create-deployment app-77 *' 1
	on doctl 'apps list-deployments app-77 --format=ID --no-header' 0 'dep-9\ndep-8\n'
	on doctl 'apps logs app-77 my-game --deployment dep-9 --type=run --tail=50' 0 'migration failed\n'
	run_script redeploy.sh "$APP" --backup=yes --ssh-key=mykey
	assert_rc 1
	assert_out_has "Redeploy failed (exit 1)."
	assert_out_has "migration failed"
	assert_out_has "Pre-redeploy backup: $OPS/games/$APP/backups/"
	assert_out_lacks "App Redeployed"
}

test_fork_sync_pushes_before_deploying() {
	setup_redeploy 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'ls-remote https://github.com/upstream-owner/my-game.git refs/heads/main' 0 "$LATEST\trefs/heads/main\n"
	on git 'fetch -q https://github.com/owner/my-game.git main:origin-head' 0
	on git 'fetch -q https://github.com/upstream-owner/my-game.git main:upstream-head' 0
	on git 'log origin-head..upstream-head --oneline' 0 'abc1234 upstream commit\n'
	on git 'push https://github.com/owner/my-game.git upstream-head:main' 0
	run_script redeploy.sh "$APP" --backup=no --yes
	assert_rc 0
	assert_out_has "Fork Synced"
	assert_order 'git push https://github.com/owner/my-game.git upstream-head:main' 'doctl apps create-deployment*'
}

run_tests
