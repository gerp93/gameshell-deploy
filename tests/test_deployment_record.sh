#!/usr/bin/env bash
# games/APP/deployed-to: the record of where a game really is. create writes it
# when it finishes, delete removes it, and delete / redeploy / funnel go by it
# ahead of deploy.conf's TARGET (which is only the default for the next deploy).
# shellcheck source=lib.sh
# shellcheck disable=SC2034 # RUN_STDIN is read by run_script in lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

record() { echo "$OPS/games/$APP/deployed-to"; }

# A normal Digital Ocean deploy (sfo3 sells every tier, one key, nothing exists yet).
setup_do_deploy() {
	need jq
	write_conf 'DROPLET_REGION=sfo3' "$@"
	stub_do_happy
	with_sql_secrets
}

# The game is on the box, but deploy.conf does not say so (TARGET removed).
holocron_game_with_default_conf() {
	setup_holocron
	sed -i '/^TARGET=/d' "$OPS/games/$APP/deploy.conf"
}

################################################################################
# create writes it

test_a_digitalocean_deploy_records_digitalocean() {
	setup_do_deploy
	run_script create.sh "$APP" --tier=2 --ssh-key=mykey
	assert_rc 0
	assert_eq "$(cat "$(record)")" "digitalocean"
}

test_a_holocron_deploy_records_holocron() {
	setup_holocron
	run_script create.sh "$APP"
	assert_rc 0
	assert_eq "$(cat "$(record)")" "holocron"
}

test_a_deploy_to_the_other_target_with_the_flag_records_where_it_went() {
	need jq
	setup_holocron
	sed -i '/^TARGET=/d' "$OPS/games/$APP/deploy.conf"
	run_script create.sh "$APP" --target=holocron
	assert_rc 0
	assert_eq "$(cat "$(record)")" "holocron"
	assert_file_lacks "$OPS/games/$APP/deploy.conf" "TARGET="
}

test_a_failed_deploy_records_nothing() {
	setup_do_deploy
	on doctl 'compute droplet create *' 1
	run_script create.sh "$APP" --tier=2 --ssh-key=mykey
	assert_rc 1
	assert_no_file "$(record)"

	setup_holocron
	on ssh '*docker build*' 1
	run_script create.sh "$APP"
	assert_rc 1
	assert_no_file "$(record)"
}

test_the_query_modes_record_nothing() {
	setup_do_deploy
	run_script create.sh "$APP" --list-tiers
	assert_rc 0
	assert_no_file "$(record)"
}

################################################################################
# create refuses to make a second copy

test_create_refuses_when_the_game_is_recorded_on_the_other_target() {
	setup_do_deploy
	echo holocron >"$(record)"
	run_script create.sh "$APP" --tier=2 --ssh-key=mykey
	assert_rc 1
	assert_out_has "my-game is already deployed to holocron"
	assert_out_has "Tear it down there first (./delete.sh my-game)"
	assert_not_called 'doctl compute droplet create*'
	assert_eq "$(cat "$(record)")" "holocron" "the record is left alone"
}

test_create_refuses_the_other_way_round_too() {
	setup_holocron
	echo digitalocean >"$(record)"
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "my-game is already deployed to digitalocean"
	assert_not_called 'ssh *'
}

test_create_on_the_recorded_target_is_not_blocked() {
	setup_do_deploy
	echo digitalocean >"$(record)"
	run_script create.sh "$APP" --tier=2 --ssh-key=mykey
	assert_rc 0
}

test_the_query_modes_are_not_blocked_by_a_record() {
	setup_do_deploy
	echo holocron >"$(record)"
	run_script create.sh "$APP" --list-tiers
	assert_rc 0
	assert_out_has "s-2vcpu-4gb-amd"
}

################################################################################
# delete clears it

test_a_digitalocean_teardown_removes_the_record() {
	write_conf
	stub_do_happy
	on doctl 'compute droplet list --format=ID,Name --no-header' 0 '555 my-game-database\n'
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 'app-77 my-game\n'
	echo digitalocean >"$(record)"
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_no_file "$(record)"
}

test_a_holocron_teardown_removes_the_record() {
	setup_holocron
	on ssh '*echo container*' 0 'container\ndatabase\nenvfile\n'
	echo holocron >"$(record)"
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_no_file "$(record)"
}

test_nothing_on_the_box_also_clears_a_stale_record() {
	setup_holocron
	on ssh '*echo container*' 0 ''
	echo holocron >"$(record)"
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_no_file "$(record)"
}

test_a_failed_teardown_keeps_the_record() {
	setup_holocron
	on ssh '*echo container*' 0 'container\ndatabase\nenvfile\n'
	on ssh '*DROP DATABASE IF EXISTS*' 1
	echo holocron >"$(record)"
	run_script delete.sh "$APP" --backup=no
	assert_rc 1
	[[ -f "$(record)" ]] || fail "the record was removed although the teardown failed"
}

################################################################################
# delete / redeploy / funnel go by the record, not by deploy.conf's TARGET

test_delete_goes_where_the_record_says_not_where_deploy_conf_says() {
	holocron_game_with_default_conf
	on ssh '*echo container*' 0 'container\ndatabase\nenvfile\n'
	echo holocron >"$(record)"
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "This game is deployed to holocron ($OPS/games/$APP/deployed-to); deploy.conf's TARGET is digitalocean. Going by where it is deployed."
	assert_remote_has 'DROP DATABASE IF EXISTS'
	assert_not_called 'doctl *'
}

test_redeploy_goes_where_the_record_says() {
	holocron_game_with_default_conf
	on ssh '*{{index .Config.Labels*' 0 ''
	echo holocron >"$(record)"
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t')"
	assert_not_called 'doctl *'
}

test_funnel_accepts_a_game_the_record_puts_on_the_home_server() {
	holocron_game_with_default_conf
	on ssh '*HOLOCRON_INFO*' 0 'HOLOCRON_INFO\trunning\tyes\t2026-12-05T10:00:00Z\tno\t\n'
	echo holocron >"$(record)"
	run_script funnel.sh "$APP" info
	assert_rc 0
	assert_out_has "HOLOCRON_INFO"
}

test_funnel_refuses_a_game_the_record_puts_on_digitalocean() {
	setup_holocron
	echo digitalocean >"$(record)"
	run_script funnel.sh "$APP" status
	assert_rc 1
	assert_out_has "my-game is not a holocron game"
	assert_not_called 'ssh *'
}

test_without_a_record_deploy_conf_decides_as_before() {
	setup_holocron
	on ssh '*{{index .Config.Labels*' 0 ''
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_out_lacks "Going by where it is deployed"
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t')"
}

test_a_record_that_agrees_with_deploy_conf_says_nothing() {
	setup_holocron
	on ssh '*{{index .Config.Labels*' 0 ''
	echo holocron >"$(record)"
	run_script redeploy.sh "$APP" --check
	assert_out_lacks "Going by where it is deployed"
}

test_an_unreadable_record_is_ignored_with_a_note() {
	setup_holocron
	on ssh '*{{index .Config.Labels*' 0 ''
	echo mars >"$(record)"
	run_script redeploy.sh "$APP" --check
	assert_rc 0
	assert_out_has "Ignoring $OPS/games/$APP/deployed-to: it should say digitalocean or holocron."
	assert_eq "$(grep '^REDEPLOY_CHECK' <<<"$OUT")" "$(printf 'REDEPLOY_CHECK\tno-app\t\t\t\t\t')"
}

run_tests
