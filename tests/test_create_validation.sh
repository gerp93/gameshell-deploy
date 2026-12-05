#!/usr/bin/env bash
# create.sh: argument handling, config loading, the allowed-apps gate, the
# --list-* query modes and the checks that run before any cloud resource exists.
# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

test_no_app_name_prints_usage() {
	run_script create.sh
	assert_rc 1
	assert_out_has "Usage: ./create.sh APP_NAME"
}

test_unknown_option_is_refused() {
	write_conf
	run_script create.sh "$APP" --frobnicate
	assert_rc 1
	assert_out_has "Unknown option: --frobnicate"
}

test_app_not_on_allowed_list_is_refused_before_config_is_read() {
	write_conf
	# A deploy.conf that would run code if sourced: the gate must refuse first.
	echo 'touch "$HOME/sourced"' >>"$OPS/games/$APP/deploy.conf"
	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=something-else")
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "is not on the allowed-apps list"
	assert_no_file "$HOME/sourced"
}

test_missing_config_is_reported() {
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "Config not found: $OPS/games/$APP/deploy.conf"
}

test_each_required_config_value_is_checked() {
	local key
	for key in APP_NAME ENV_VAR_PREFIX DB_NAME HTTP_PORT GIT_REPO; do
		write_conf
		sed -i "/^$key=/d" "$OPS/games/$APP/deploy.conf"
		run_script create.sh "$APP"
		assert_rc 1 "missing $key"
		assert_out_has "deploy.conf must set $key"
	done
}

test_app_name_in_config_must_also_be_allowed() {
	write_conf
	sed -i 's/^APP_NAME=.*/APP_NAME=other-app/' "$OPS/games/$APP/deploy.conf"
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "is not on the allowed-apps list"
}

test_unquoted_extra_env_vars_with_spaces_is_caught_before_sourcing() {
	write_conf 'EXTRA_ENV_VARS=+A +B'
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "contains spaces but isn't quoted"
	assert_out_lacks "command not found"
}

test_unknown_target_in_config_is_refused() {
	write_conf 'TARGET=mars'
	run_script create.sh "$APP"
	assert_rc 1
	assert_out_has "Unknown TARGET: mars"
}

test_target_flag_overrides_config_and_is_validated() {
	write_conf 'TARGET=holocron'
	run_script create.sh "$APP" --target=mars
	assert_rc 1
	assert_out_has "Unknown TARGET: mars"
}

test_list_ssh_keys_needs_no_app_and_prints_only_keys_present_locally() {
	run_script create.sh --list-ssh-keys
	assert_rc 0
	assert_eq "$OUT" "mykey" "the DigitalOcean key whose fingerprint matches a local key"
	assert_not_called 'doctl compute droplet*'
}

test_list_ssh_keys_prints_nothing_when_no_local_key_matches() {
	rm -f "$HOME/.ssh/id_test.pub"
	run_script create.sh --list-ssh-keys
	assert_rc 0
	assert_eq "$OUT" "" "no output"
}

test_list_tiers_reports_tiers_available_in_the_region() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	run_script create.sh "$APP" --list-tiers
	assert_rc 0
	assert_eq "$OUT" "$(printf '1\ts-1vcpu-1gb-amd\tbasic-xs\t$17/month, $0.02518/hour\n2\ts-2vcpu-4gb-amd\tbasic-s\t$48/month, $0.07155/hour\n3\ts-4vcpu-8gb-amd\tbasic-m\t$96/month, $0.14273/hour')"
	assert_not_called 'git*'
}

test_list_tiers_keeps_stable_numbers_when_some_tiers_are_missing() {
	need jq
	write_conf 'DROPLET_REGION=nyc1' # only the smallest tier is sold in nyc1
	stub_do_happy
	run_script create.sh "$APP" --list-tiers
	assert_rc 0
	assert_eq "$OUT" "$(printf '1\ts-1vcpu-1gb-amd\tbasic-xs\t$17/month, $0.02518/hour')"
}

test_list_tiers_is_empty_in_a_region_that_sells_none() {
	need jq
	write_conf # default region nyc3 sells none of the three sizes
	stub_do_happy
	run_script create.sh "$APP" --list-tiers
	assert_rc 0
	assert_eq "$OUT" ""
}

test_region_flag_overrides_config_for_list_tiers() {
	need jq
	write_conf 'DROPLET_REGION=nyc3'
	stub_do_happy
	run_script create.sh "$APP" --list-tiers --region=nyc1
	assert_rc 0
	assert_out_has "s-1vcpu-1gb-amd"
}

test_list_regions_prints_regions_that_offer_a_tier() {
	need jq
	write_conf
	stub_do_happy
	run_script create.sh "$APP" --list-regions
	assert_rc 0
	assert_eq "$OUT" "$(printf 'sfo3\tSan Francisco 3\nnyc1\tNew York 1')"
}

test_list_modes_fail_loudly_when_tier_availability_is_unknown() {
	need jq
	write_conf
	stub_do_happy
	on doctl 'compute size list -o json' 0 '[]'
	run_script create.sh "$APP" --list-tiers
	assert_rc 4
	assert_out_has "Could not determine tier availability"
}

test_list_modes_need_jq() {
	if have jq; then
		echo "SKIP: jq is installed (this checks the no-jq path)"
		exit 0
	fi
	write_conf
	run_script create.sh "$APP" --list-tiers
	assert_rc 3
	assert_out_has "jq is required for --list-tiers/--list-regions"
}

test_tier_flag_must_be_1_2_or_3() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	local bad
	for bad in 0 4 x; do
		run_script create.sh "$APP" --tier="$bad" --ssh-key=mykey
		assert_rc 1 "--tier=$bad"
		assert_out_has "Invalid --tier value: $bad"
	done
}

test_tier_flag_unavailable_in_region_is_refused_with_the_available_ones() {
	need jq
	write_conf 'DROPLET_REGION=nyc1'
	stub_do_happy
	run_script create.sh "$APP" --tier=2 --ssh-key=mykey
	assert_rc 1
	assert_out_has "Tier 2 (s-2vcpu-4gb-amd) is not available in region nyc1."
	assert_out_has '1) $17/month, $0.02518/hour'
	assert_not_called 'doctl compute droplet create*'
}

test_missing_sql_secrets_are_reported_before_any_droplet() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 1
	assert_out_has "Environment variable not found: DEPLOY_SQL_USER"
	RUN_ENV+=("DEPLOY_SQL_USER=dbuser")
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_out_has "Environment variable not found: DEPLOY_SQL_PASSWORD"
	assert_not_called 'doctl compute droplet create*'
}

test_extra_env_vars_are_resolved_and_validated_before_any_droplet() {
	need jq
	write_conf 'DROPLET_REGION=sfo3' 'EXTRA_ENV_VARS="+YT_KEY, PLAIN_KEY"'
	stub_do_happy
	with_sql_secrets

	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 1 "neither set"
	assert_out_has "Environment variable not found: MY_GAME_YT_KEY"

	RUN_ENV+=("MY_GAME_YT_KEY=abc")
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_out_has "Environment variable not found: PLAIN_KEY"

	RUN_ENV+=("PLAIN_KEY=line1"$'\n'"line2")
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_out_has "Environment variable PLAIN_KEY contains a newline"
	assert_not_called 'doctl compute droplet create*'
}

test_extra_env_vars_names_must_be_identifiers() {
	need jq
	write_conf 'DROPLET_REGION=sfo3' 'EXTRA_ENV_VARS=bad-name'
	stub_do_happy
	with_sql_secrets
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 1
	assert_out_has "Invalid EXTRA_ENV_VARS name: bad-name"

	write_conf 'DROPLET_REGION=sfo3' 'EXTRA_ENV_VARS=+'
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 1
	assert_out_has "Invalid EXTRA_ENV_VARS name: +"
}

test_missing_branch_is_reported_before_any_droplet() {
	need jq
	write_conf 'DROPLET_REGION=sfo3' 'GIT_BRANCH=nope'
	stub_do_happy
	with_sql_secrets
	on git '*ls-remote --exit-code --heads*' 2
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 1
	assert_out_has "Branch not found in owner/my-game: nope"
	assert_not_called 'doctl compute droplet create*'
}

test_default_branch_is_detected_when_none_is_configured() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	with_sql_secrets
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 0
	assert_out_has "Deploying Branch: main (default branch of owner/my-game)"
}

test_ssh_key_must_exist_and_be_unambiguous() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	with_sql_secrets
	run_script create.sh "$APP" --tier=1 --ssh-key=ghost
	assert_rc 1
	assert_out_has "SSH Key ID not found"

	on doctl 'compute ssh-key list --format=ID,Name --no-header' 0 '123 mykey\n456 mykey-2\n'
	run_script create.sh "$APP" --tier=1 --ssh-key=my
	assert_rc 1
	assert_out_has '"my" matches more than one SSH key:'
	assert_out_has "Be more specific with --ssh-key."

	# Exact name wins over a longer one that merely contains it.
	run_script create.sh "$APP" --tier=1 --ssh-key=mykey
	assert_rc 0
	assert_called 'doctl compute droplet create my-game-database --ssh-keys=123 *'
}

test_ssh_key_that_is_not_on_this_machine_is_refused() {
	need jq
	write_conf 'DROPLET_REGION=sfo3'
	stub_do_happy
	with_sql_secrets
	run_script create.sh "$APP" --tier=1 --ssh-key=other
	assert_rc 1
	assert_out_has 'DigitalOcean SSH key "other" is not on this machine'
	assert_not_called 'doctl compute droplet create*'
}

run_tests
