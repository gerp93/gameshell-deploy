#!/usr/bin/env bash
# targets/holocron.sh: the checks on deploy.conf values and the ssh target that run
# before anything is sent to the box (every value ends up inside a remote script,
# so each is held to a strict pattern).
# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# conf_error LINE... MESSAGE: with these extra deploy.conf lines, delete.sh (which
# loads the config first thing) refuses with MESSAGE and has not touched the box.
rejects() {
	local message="${*: -1}"
	set -- "${@:1:$#-1}"
	setup_holocron "$@"
	run_script delete.sh "$APP" --backup=no
	assert_rc 1 "$*"
	assert_out_has "$message"
	assert_not_called 'ssh *'
}

test_host_port_is_required() {
	write_conf 'TARGET=holocron'
	RUN_ENV+=("HOLOCRON_SSH_TARGET=user@box.example")
	run_script delete.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "deploy.conf must set HOLOCRON_HOST_PORT for TARGET=holocron"
}

test_host_port_must_be_a_usable_port() {
	rejects 'HOLOCRON_HOST_PORT=abc' "HOLOCRON_HOST_PORT must be a port from 1024 to 65535: abc"
	rejects 'HOLOCRON_HOST_PORT=80' "HOLOCRON_HOST_PORT must be a port from 1024 to 65535: 80"
	rejects 'HOLOCRON_HOST_PORT=70000' "HOLOCRON_HOST_PORT must be a port from 1024 to 65535: 70000"
}

test_host_port_cannot_be_one_the_box_already_uses() {
	local port
	for port in 2283 8080; do
		rejects "HOLOCRON_HOST_PORT=$port" "HOLOCRON_HOST_PORT $port is used by something else on the box"
	done
}

test_values_that_end_up_in_remote_scripts_are_validated() {
	rejects 'ENV_VAR_PREFIX=lower' "ENV_VAR_PREFIX must be UPPER_SNAKE_CASE: lower"
	rejects 'DB_NAME=1bad' "DB_NAME must be letters, digits and underscores: 1bad"
	rejects 'DB_NAME="a;drop"' "DB_NAME must be letters, digits and underscores: a;drop"
	rejects 'HTTP_PORT=x' "HTTP_PORT must be a number: x"
	rejects 'GIT_REPO=noslash' "GIT_REPO must be owner/name: noslash"
	rejects 'GIT_UPSTREAM=bad' "GIT_UPSTREAM must be owner/name: bad"
	rejects 'GIT_BRANCH="a;b"' "GIT_BRANCH has characters this target does not accept: a;b"
	rejects 'GIT_BRANCH=-x' "GIT_BRANCH has characters this target does not accept: -x"
}

test_publish_and_resource_settings_are_validated() {
	rejects 'HOLOCRON_BIND=10.0.0.1' "HOLOCRON_BIND must be 127.0.0.1 or 0.0.0.0: 10.0.0.1"
	rejects 'HOLOCRON_CPUS=lots' "HOLOCRON_CPUS must be a number: lots"
	rejects 'HOLOCRON_MEMORY=big' "HOLOCRON_MEMORY must look like 512m or 1g: big"
	rejects 'HOLOCRON_FUNNEL_PORT=80' "HOLOCRON_FUNNEL_PORT must be 443, 8443 or 10000"
}

test_valid_optional_settings_are_accepted() {
	setup_holocron 'HOLOCRON_BIND=0.0.0.0' 'HOLOCRON_CPUS=1.5' 'HOLOCRON_MEMORY=1g' 'HOLOCRON_FUNNEL_PORT=8443' 'GIT_BRANCH=feature/x_1.0'
	on ssh '*echo container*' 0 ''
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_out_has "Nothing to delete"
}

test_the_ssh_target_must_be_given() {
	write_conf 'TARGET=holocron' 'HOLOCRON_HOST_PORT=12016'
	RUN_ENV+=("HOLOCRON_ENV_FILE=$T/does-not-exist.env")
	run_script delete.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "No ssh target for the box."
}

test_the_ssh_target_can_come_from_an_env_file() {
	write_conf 'TARGET=holocron' 'HOLOCRON_HOST_PORT=12016'
	printf 'OTHER=1\nDEPLOY_TARGET="kaleb@holocron"\n' >"$T/deploy.env"
	RUN_ENV+=("HOLOCRON_ENV_FILE=$T/deploy.env")
	on ssh '*' 0
	run_script delete.sh "$APP" --backup=no
	assert_rc 0
	assert_called 'ssh -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=20 kaleb@holocron *'
}

test_the_environment_wins_over_the_env_file_and_ssh_program_can_be_replaced() {
	write_conf 'TARGET=holocron' 'HOLOCRON_HOST_PORT=12016'
	printf 'DEPLOY_TARGET=file@host\n' >"$T/deploy.env"
	cp "$TESTS_DIR/stubs/stub" "$STUB_BIN/ssh.exe" && chmod +x "$STUB_BIN/ssh.exe"
	RUN_ENV+=("HOLOCRON_ENV_FILE=$T/deploy.env" "HOLOCRON_SSH_TARGET=env@host" "HOLOCRON_SSH=ssh.exe")
	on ssh.exe '*' 0
	run_script delete.sh "$APP" --backup=no
	assert_called 'ssh.exe * env@host *'
	assert_not_called 'ssh *'
}

test_an_ssh_target_with_odd_characters_is_refused() {
	write_conf 'TARGET=holocron' 'HOLOCRON_HOST_PORT=12016'
	RUN_ENV+=('HOLOCRON_SSH_TARGET=-oProxyCommand=evil')
	run_script delete.sh "$APP" --backup=no
	assert_rc 1
	assert_out_has "The ssh target has characters this target does not accept."
	RUN_ENV+=('HOLOCRON_SSH_TARGET=user@host;rm')
	run_script delete.sh "$APP" --backup=no
	assert_out_has "The ssh target has characters this target does not accept."
	assert_not_called 'ssh *'
}

test_every_entry_script_validates_the_config_before_touching_the_box() {
	setup_holocron 'HOLOCRON_HOST_PORT=80'
	local script
	for script in "create.sh $APP" "delete.sh $APP" "redeploy.sh $APP" "funnel.sh $APP info"; do
		# shellcheck disable=SC2086
		run_script $script
		assert_rc 1 "$script"
		assert_out_has "HOLOCRON_HOST_PORT must be a port from 1024 to 65535: 80"
	done
	assert_not_called 'ssh *'
}

run_tests
