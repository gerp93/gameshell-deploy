#!/usr/bin/env bash
# create.sh on the Digital Ocean target: the calls it makes in order, the files it
# renders from templates/, backups, fork sync and each way it stops partway.
# shellcheck source=lib.sh
# shellcheck disable=SC2034 # RUN_STDIN is read by run_script in lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# A normal deploy: sfo3 sells every tier, one key, no droplet or app yet.
setup_deploy() {
	need jq
	write_conf 'DROPLET_REGION=sfo3' "$@"
	stub_do_happy
	with_sql_secrets
}

deploy() { run_script create.sh "$APP" --tier=2 --ssh-key=mykey "$@"; }

test_happy_path_makes_the_expected_calls_in_order() {
	setup_deploy
	deploy
	assert_rc 0
	assert_out_has "Droplet Created"
	assert_out_has "Droplet Finished Setup"
	assert_out_has "Creating Fresh Database..."
	assert_out_has "App URL: https://my-game.ondigitalocean.app"
	assert_order \
		'doctl compute size list -o json' \
		'doctl compute ssh-key list --format=ID,Name --no-header' \
		'doctl compute droplet list --format=Name --no-header' \
		'doctl compute droplet create my-game-database --ssh-keys=123 --region=sfo3 --image=centos-stream-10-x64 --size=s-2vcpu-4gb-amd --user-data-file=* --format=PublicIPv4 --no-header --wait' \
		'ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no root@203.0.113.7 test -f /root/.gameshell-setup-complete' \
		"ssh root@203.0.113.7 mariadb -e 'CREATE DATABASE IF NOT EXISTS my_game;'" \
		'doctl apps list --format=Spec.Name --no-header' \
		'doctl apps create --spec=* --format=DefaultIngress --no-header --wait'
	assert_not_called 'scp*'
	assert_no_unstubbed
	assert_no_leftovers
}

test_droplet_setup_script_is_rendered_from_the_template() {
	setup_deploy
	deploy
	local setup="$STUB_DIR/files/doctl.user-data-file"
	assert_file_has "$setup" "mariadb -e \"CREATE USER 'dbuser'@'%';\""
	assert_file_has "$setup" "PASSWORD('dbpass')"
	assert_file_has "$setup" "CREATE DATABASE my_game CHARACTER SET"
	assert_file_lacks "$setup" "REPLACE_"
}

test_app_spec_is_rendered_from_the_template() {
	setup_deploy
	deploy
	local spec="$STUB_DIR/files/doctl.spec"
	assert_file_lacks "$spec" "REPLACE_"
	assert_file_has "$spec" "name: my-game"
	assert_file_has "$spec" "repo: owner/my-game"
	assert_file_has "$spec" "branch: main"
	assert_file_has "$spec" "MY_GAME_SQL_HOST"
	assert_file_has "$spec" "203.0.113.7"
	assert_file_has "$spec" "basic-s"
	assert_file_has "$spec" "2016"
}

test_a_slash_in_git_repo_or_branch_renders_fine() {
	setup_deploy 'GIT_REPO=some-owner/some-repo' 'GIT_BRANCH=feature/x'
	on git '*ls-remote --exit-code --heads*' 0
	deploy
	assert_rc 0
	assert_file_has "$STUB_DIR/files/doctl.spec" "repo: some-owner/some-repo"
	assert_file_has "$STUB_DIR/files/doctl.spec" "branch: feature/x"
}

test_tier_flag_picks_the_droplet_and_app_size() {
	setup_deploy
	run_script create.sh "$APP" --tier=3 --ssh-key=mykey
	assert_rc 0
	assert_called 'doctl compute droplet create * --size=s-4vcpu-8gb-amd *'
	assert_file_has "$STUB_DIR/files/doctl.spec" "basic-m"
}

test_region_and_image_come_from_config_and_the_flag_wins_for_region() {
	setup_deploy 'DROPLET_IMAGE=ubuntu-24-04-x64'
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey --region=nyc1
	assert_rc 0
	assert_called 'doctl compute droplet create * --region=nyc1 --image=ubuntu-24-04-x64 *'
}

test_the_tracked_templates_and_config_are_never_modified() {
	setup_deploy
	local before after
	before=$(cd "$OPS" && find templates games -type f ! -name deployed-to -exec cksum {} + | sort)
	deploy
	after=$(cd "$OPS" && find templates games -type f ! -name deployed-to -exec cksum {} + | sort)
	assert_eq "$after" "$before" "templates/ and games/ unchanged"
}

test_extra_env_vars_from_the_environment_land_in_the_spec_before_github() {
	setup_deploy 'EXTRA_ENV_VARS="+YT_KEY OTHER_KEY"'
	RUN_ENV+=('MY_GAME_YT_KEY=abc/def|ghi' 'OTHER_KEY=has "quotes" and \back')
	deploy
	assert_rc 0
	assert_out_has "Extra Env Vars Injected"
	local spec="$STUB_DIR/files/doctl.spec"
	assert_file_has "$spec" "  - key: MY_GAME_YT_KEY"
	assert_file_has "$spec" 'value: "abc/def|ghi"'
	assert_file_has "$spec" '  - key: OTHER_KEY'
	assert_file_has "$spec" 'value: "has \"quotes\" and \\back"'
	assert_file_has "$spec" "scope: RUN_AND_BUILD_TIME"
	# They sit in the envs list, ahead of the service's github: block.
	local keypos githubpos
	keypos=$(grep -n 'key: OTHER_KEY' "$spec" | cut -d: -f1)
	githubpos=$(grep -n '^  github:' "$spec" | cut -d: -f1)
	[[ "$keypos" -lt "$githubpos" ]] || fail "extra env vars (line $keypos) should come before github: (line $githubpos)"
	assert_no_leftovers
}

test_extra_env_vars_can_come_from_a_yaml_file_instead_of_the_environment() {
	setup_deploy 'EXTRA_ENV_VARS=+YT_KEY'
	printf '  - key: MY_GAME_YT_KEY\n    scope: RUN_AND_BUILD_TIME\n    value: "from-gui"\n' >"$T/extra.yaml"
	RUN_ENV+=("EXTRA_ENV_YAML_FILE=$T/extra.yaml")
	deploy
	assert_rc 0
	assert_file_has "$STUB_DIR/files/doctl.spec" 'value: "from-gui"'
	assert_out_has "  MY_GAME_YT_KEY"
}

test_a_yaml_file_missing_a_configured_key_is_refused() {
	setup_deploy 'EXTRA_ENV_VARS=+YT_KEY'
	printf '  - key: SOMETHING_ELSE\n    scope: RUN_AND_BUILD_TIME\n    value: "x"\n' >"$T/extra.yaml"
	RUN_ENV+=("EXTRA_ENV_YAML_FILE=$T/extra.yaml")
	deploy
	assert_rc 1
	assert_out_has "EXTRA_ENV_YAML_FILE is missing MY_GAME_YT_KEY"
	assert_not_called 'doctl compute droplet create*'
}

test_without_extra_env_vars_the_spec_holds_only_sql_credentials() {
	setup_deploy
	deploy
	assert_out_has "No EXTRA_ENV_VARS in deploy.conf and no EXTRA_ENV_YAML_FILE"
}

test_existing_droplet_stops_before_creating_anything() {
	setup_deploy
	on doctl 'compute droplet list --format=Name --no-header' 0 'my-game-database\n'
	deploy
	assert_rc 1
	assert_out_has "Droplet already exists"
	assert_not_called 'doctl compute droplet create*'
	assert_no_leftovers
}

test_existing_app_stops_after_the_droplet_without_creating_the_app() {
	setup_deploy
	on doctl 'apps list --format=Spec.Name --no-header' 0 'my-game\n'
	deploy
	assert_rc 1
	assert_out_has "App already exists"
	assert_not_called 'doctl apps create*'
}

test_size_not_sold_in_region_explains_how_to_fix_it() {
	setup_deploy
	on doctl 'compute droplet create *' 1 'Error: Size is not available in this region\n'
	deploy
	assert_rc 1
	assert_out_has "DROPLET_SIZE (s-2vcpu-4gb-amd) is not available in region (sfo3)."
	assert_not_called 'ssh *'
	assert_no_leftovers
}

test_other_droplet_create_failures_exit_without_the_size_hint() {
	setup_deploy
	on doctl 'compute droplet create *' 1 'Error: boom\n'
	deploy
	assert_rc 1
	assert_out_has "Error: boom"
	assert_out_lacks "is not available in region"
}

test_a_noisy_droplet_ip_is_looked_up_again_from_the_droplet_list() {
	setup_deploy
	on doctl 'compute droplet create *' 0 'Notice: droplet is booting\n'
	deploy
	assert_rc 0
	assert_called 'sleep 10'
	assert_called 'ssh * root@203.0.113.7 test -f /root/.gameshell-setup-complete'
}

test_droplet_that_never_finishes_setup_is_deleted() {
	setup_deploy
	on ssh '*test -f /root/.gameshell-setup-complete*' 1
	on ssh '*tail -n 60*' 0 'cloud-init: running\n'
	on ssh '*tail -c 300*' 0 'installing mariadb\n'
	deploy
	assert_rc 1
	assert_out_has "Droplet never finished setup."
	assert_out_has "Deleting droplet..."
	assert_called 'doctl compute droplet delete 555 --force'
	assert_not_called 'doctl apps create*'
	assert_eq "$(count_calls 'sleep 15s')" "39" "waits between the 40 checks"
}

test_a_backup_is_decrypted_and_restored_into_the_droplet() {
	need gpg
	setup_deploy
	make_backup 20260101000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	deploy
	assert_rc 0
	assert_out_has "Restoring Database from Backup..."
	assert_called 'scp -o StrictHostKeyChecking=no * root@203.0.113.7:/root/restore.sql'
	assert_called 'ssh root@203.0.113.7 mariadb my_game < /root/restore.sql'
	assert_not_called "*CREATE DATABASE IF NOT EXISTS*"
}

# Today create.sh leaves the decrypted dump on disk beside the .gpg it came from
# (the backups/ directory is git-ignored). If that changes, update this test.
test_the_decrypted_dump_is_left_next_to_the_encrypted_backup() {
	need gpg
	setup_deploy
	make_backup 20260101000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	deploy
	assert_rc 0
	assert_file_has "$OPS/games/$APP/backups/20260101000000_backup_my-game.sql" "-- Dump completed on"
}

test_the_newest_backup_is_the_one_restored() {
	need gpg
	setup_deploy
	make_backup 20260101000000_backup_my-game
	make_backup 20260202000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=pw")
	deploy
	assert_rc 0
	assert_called "scp -o StrictHostKeyChecking=no $OPS/games/$APP/backups/20260202000000_backup_my-game.sql root@*"
}

test_a_wrong_gpg_passphrase_stops_before_any_droplet() {
	need gpg
	setup_deploy
	make_backup 20260101000000_backup_my-game
	RUN_ENV+=("GPG_PASSPHRASE=wrong")
	deploy
	assert_rc 2 "gpg fails and set -e stops the script"
	assert_not_called 'doctl compute droplet create*'
}

test_fork_sync_pushes_upstream_commits_when_confirmed_with_yes() {
	setup_deploy 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'fetch -q https://github.com/*' 0
	on git 'log origin-head..upstream-head --oneline' 0 'abc1234 a new upstream commit\n'
	on git 'push https://github.com/owner/my-game.git upstream-head:main' 0
	deploy --yes
	assert_rc 0
	assert_out_has "Checking Fork Sync (owner/my-game vs upstream-owner/my-game, branch main)..."
	assert_out_has "abc1234 a new upstream commit"
	assert_out_has "Auto-confirming push (--yes)"
	assert_out_has "Fork Synced"
	assert_called 'git push https://github.com/owner/my-game.git upstream-head:main'
}

test_fork_sync_declined_at_the_prompt_stops_the_deploy() {
	setup_deploy 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'fetch -q https://github.com/*' 0
	on git 'log origin-head..upstream-head --oneline' 0 'abc1234 a new upstream commit\n'
	echo n >"$T/answer"
	RUN_STDIN="$T/answer"
	deploy
	assert_rc 1
	assert_out_has "Push cancelled by user. Exiting script."
	assert_not_called 'git push*'
	assert_not_called 'doctl compute droplet create*'
	assert_no_leftovers
}

test_fork_sync_does_nothing_when_the_fork_is_current() {
	setup_deploy 'GIT_UPSTREAM=upstream-owner/my-game'
	on git 'fetch -q https://github.com/*' 0
	on git 'log origin-head..upstream-head --oneline' 0 ''
	deploy
	assert_rc 0
	assert_out_has "Fork is up to date with upstream."
	assert_not_called 'git push*'
}

test_fork_sync_is_skipped_when_upstream_equals_the_repo() {
	setup_deploy 'GIT_UPSTREAM=owner/my-game'
	deploy
	assert_rc 0
	assert_out_lacks "Checking Fork Sync"
}

run_tests
