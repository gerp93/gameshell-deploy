# shellcheck shell=bash
################################################################################
# Test helpers for the deploy scripts. Sourced by tests/test_*.sh; not run alone.
#
# Each test_* function runs in its own subshell against a fresh sandbox: a copy of
# the scripts, a games/ directory, and stand-ins for doctl/ssh/scp/git/etc. on PATH
# (tests/stubs/stub). Nothing here touches a cloud account, the network or the
# operator's own ~/.ssh or gpg keys. See tests/README.md.
################################################################################

TESTS_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_DIR=$(dirname "$TESTS_DIR")

APP=my-game

have() { command -v "$1" >/dev/null 2>&1; }

################################################################################
# assertions (each records a failure and carries on, so one run shows them all)

fail() {
	echo "    FAIL: $*"
	: >"$T/failed"
}

assert_eq() { # actual expected message
	[[ "$1" == "$2" ]] || fail "${3:-values differ}: expected [$2], got [$1]"
}

assert_rc() { # expected message
	[[ "$RC" == "$1" ]] || fail "${2:-exit status}: expected $1, got $RC. Output:"$'\n'"$(sed 's/^/        /' <<<"$OUT")"
}

assert_out_has() { # text
	[[ "$OUT" == *"$1"* ]] || fail "output does not contain [$1]. Output:"$'\n'"$(sed 's/^/        /' <<<"$OUT")"
}

assert_out_lacks() { # text
	[[ "$OUT" != *"$1"* ]] || fail "output unexpectedly contains [$1]"
}

assert_file_has() { # file text
	if [[ ! -f "$1" ]]; then
		fail "$1 does not exist"
	elif ! grep -qF -- "$2" "$1"; then
		fail "$1 does not contain [$2]. It contains:"$'\n'"$(sed 's/^/        /' "$1")"
	fi
}

assert_file_lacks() { # file text
	if [[ -f "$1" ]] && grep -qF -- "$2" "$1"; then
		fail "$1 unexpectedly contains [$2]"
	fi
}

assert_no_file() { # path
	[[ ! -e "$1" ]] || fail "$1 should not exist"
}

assert_called() { # glob over the call log lines, e.g. 'doctl apps create*'
	local line
	while IFS= read -r line; do
		# shellcheck disable=SC2053
		[[ "$line" == $1 ]] && return 0
	done <"$STUB_LOG"
	fail "no call matching [$1]. Calls were:"$'\n'"$(sed 's/^/        /' "$STUB_LOG")"
}

assert_not_called() { # glob
	local line
	while IFS= read -r line; do
		# shellcheck disable=SC2053
		[[ "$line" == $1 ]] && {
			fail "unexpected call matching [$1]: $line"
			return
		}
	done <"$STUB_LOG"
}

# assert_order GLOB... : each glob matches a call, in this order (others may sit between).
assert_order() {
	local want line i=0 pats=("$@")
	while IFS= read -r line; do
		[[ $i -lt ${#pats[@]} ]] || break
		# shellcheck disable=SC2053
		[[ "$line" == ${pats[$i]} ]] && i=$((i + 1))
	done <"$STUB_LOG"
	if [[ $i -lt ${#pats[@]} ]]; then
		want=${pats[$i]}
		fail "calls out of order or missing: [$want] never came after the earlier ones. Calls were:"$'\n'"$(sed 's/^/        /' "$STUB_LOG")"
	fi
}

assert_no_unstubbed() {
	if grep -q '^UNSTUBBED ' "$STUB_LOG"; then
		fail "a script made calls the test did not expect: $(grep '^UNSTUBBED ' "$STUB_LOG" | head -3 | tr '\n' ';')"
	fi
}

# assert_no_leftovers: the scripts' temp files (rendered setup.sh / spec.yaml hold
# secrets) must be gone once the script exits, however it exits.
assert_no_leftovers() {
	local left
	left=$(find "$T/tmp" -mindepth 1 2>/dev/null | head -5)
	[[ -z "$left" ]] || fail "temp files left behind: $left"
}

# Counts calls matching a glob.
count_calls() {
	local line n=0
	while IFS= read -r line; do
		# shellcheck disable=SC2053
		[[ "$line" == $1 ]] && n=$((n + 1))
	done <"$STUB_LOG"
	echo "$n"
}

# The text of every remote script sent over ssh (targets/holocron.sh), joined.
remote_scripts() { cat "$STUB_DIR"/scripts/*.sh 2>/dev/null || true; }

assert_remote_has() { # text
	remote_scripts | grep -qF -- "$1" || fail "no remote script contains [$1]"
}

# assert_remote_order TEXT...: remote scripts containing each text (fixed string)
# were sent in this order (one script can satisfy one text).
assert_remote_order() {
	local pats=("$@") i=0 f
	while IFS= read -r f; do
		[[ $i -lt ${#pats[@]} ]] || break
		if grep -qF -- "${pats[$i]}" "$STUB_DIR/scripts/$f"; then i=$((i + 1)); fi
	done < <(ls "$STUB_DIR/scripts" 2>/dev/null | sort -n)
	[[ $i -ge ${#pats[@]} ]] || fail "remote scripts out of order or missing: [${pats[$i]}] never came after the earlier ones"
}

# The stdin one stubbed call received that contained TEXT (e.g. data piped over ssh).
stdin_with() {
	grep -lF -- "$1" "$STUB_DIR"/stdin.* 2>/dev/null | head -1
}

assert_remote_lacks() { # text
	if remote_scripts | grep -qF -- "$1"; then fail "a remote script unexpectedly contains [$1]"; fi
}

################################################################################
# sandbox

# on CMD GLOB CODE [OUTPUT]: answer calls to CMD whose arguments match GLOB. The
# newest rule wins, so a test can override the defaults below. See tests/stubs/stub.
on() {
	local file="$STUB_DIR/$1.rules" tmp
	tmp=$(mktemp "$T/rules.XXXXXX")
	printf '%s\t%s\t%s\n' "$2" "$3" "${4:-}" >"$tmp"
	[[ -f "$file" ]] && cat "$file" >>"$tmp"
	mv "$tmp" "$file"
}

new_sandbox() {
	T=$(mktemp -d)
	OPS="$T/ops"
	STUB_BIN="$T/bin"
	STUB_DIR="$T/stubs"
	STUB_LOG="$T/calls.log"
	HOME="$T/home"
	GNUPGHOME="$T/gnupg"
	mkdir -p "$OPS" "$STUB_BIN" "$STUB_DIR" "$T/tmp" "$HOME/.ssh" "$GNUPGHOME"
	chmod 700 "$GNUPGHOME"
	: >"$STUB_LOG"
	cp "$REPO_DIR"/{create,delete,redeploy,funnel}.sh "$OPS/"
	cp -r "$REPO_DIR/templates" "$REPO_DIR/targets" "$REPO_DIR/lib" "$OPS/"
	local cmd
	for cmd in doctl ssh scp sleep ssh-keygen ssh-add git; do
		cp "$TESTS_DIR/stubs/stub" "$STUB_BIN/$cmd"
		chmod +x "$STUB_BIN/$cmd"
	done
	PATH="$STUB_BIN:$PATH"
	RUN_ENV=("GAMESHELL_DEPLOY_ALLOWED_APPS=$APP")
	# Calls every test makes the same way unless it says otherwise.
	on sleep '*' 0
	# Only the local, offline git calls run for real; anything that would touch a
	# remote must be stubbed by the test (otherwise it is UNSTUBBED, never the network).
	on git 'init -q' real
	on git '-C * init -q' real
	on git '-C * rev-parse --is-inside-work-tree' real
	on git '-C * remote get-url upstream' real
	on git '*ls-remote*--symref*HEAD*' 0 'ref: refs/heads/main\tHEAD\n0123456789abcdef0123456789abcdef01234567\tHEAD\n'
	on ssh-add '*' 1
	printf 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItest test@example\n' >"$HOME/.ssh/id_test.pub"
	on ssh-keygen '-lf * -E md5' 0 '256 MD5:aa:bb:cc:dd test@example (ED25519)\n'
	on doctl 'compute ssh-key list --format=Name,FingerPrint*' 0 'mykey aa:bb:cc:dd\nother 11:22:33:44\n'
}

# A deploy.conf for APP. Extra KEY=value lines can be passed as arguments.
write_conf() {
	mkdir -p "$OPS/games/$APP/backups"
	{
		cat <<EOF
APP_NAME=$APP
ENV_VAR_PREFIX=MY_GAME
DB_NAME=my_game
HTTP_PORT=2016
GIT_REPO=owner/my-game
EOF
		[[ $# -eq 0 ]] || printf '%s\n' "$@"
	} >"$OPS/games/$APP/deploy.conf"
}

# Answers for a clean Digital Ocean create: size list covers sfo3, one SSH key, no
# existing droplet or app. Tests override single rules from here.
stub_do_happy() {
	on doctl 'compute size list -o json' 0 "@$TESTS_DIR/fixtures/size-list.json"
	on doctl 'compute region list --format=Slug,Name --no-header' 0 'sfo3 San Francisco 3\nnyc1 New York 1\nnyc3 New York 3\n'
	on doctl 'compute ssh-key list --format=ID,Name --no-header' 0 '123 mykey\n456 other\n'
	on doctl 'compute droplet list --format=Name --no-header' 0 ''
	on doctl 'compute droplet create *' 0 '203.0.113.7\n'
	on doctl 'compute droplet list --format=ID,Name --no-header' 0 '555 my-game-database\n'
	on doctl 'compute droplet list --format=PublicIPv4,Name --no-header' 0 '203.0.113.7 my-game-database\n'
	on doctl 'compute droplet delete *' 0 ''
	on doctl 'apps list --format=Spec.Name --no-header' 0 ''
	on doctl 'apps list --format=ID,Spec.Name --no-header' 0 ''
	on doctl 'apps list --format=DefaultIngress,Spec.Name --no-header' 0 ''
	on doctl 'apps create *' 0 'https://my-game.ondigitalocean.app\n'
	on doctl 'apps delete *' 0 ''
	on ssh '*test -f /root/.gameshell-setup-complete*' 0
	on ssh '*' 0
	on scp '*' 0
}

# run_script SCRIPT ARGS...: runs one of the copied scripts with a scrubbed
# environment (RUN_ENV adds to it; RUN_STDIN feeds answers to prompts), leaving the
# exit status in RC and stdout+stderr in OUT.
run_script() {
	local script=$1
	shift
	set +e
	env -i PATH="$PATH" HOME="$HOME" GNUPGHOME="$GNUPGHOME" TMPDIR="$T/tmp" \
		STUB_DIR="$STUB_DIR" STUB_LOG="$STUB_LOG" STUB_BIN="$STUB_BIN" \
		"${RUN_ENV[@]}" bash "$OPS/$script" "$@" >"$T/out" 2>&1 <"${RUN_STDIN:-/dev/null}"
	RC=$?
	OUT=$(<"$T/out")
}

# Operator secrets a Digital Ocean create needs.
with_sql_secrets() {
	RUN_ENV+=("DEPLOY_SQL_USER=dbuser" "DEPLOY_SQL_PASSWORD=dbpass")
}

# A home-server (TARGET=holocron) game: config plus the box's ssh address. The
# shared database answers healthy and every remote script succeeds quietly unless a
# test adds a rule for it (rules match the decoded script text; see tests/stubs/stub).
setup_holocron() {
	write_conf 'TARGET=holocron' 'HOLOCRON_HOST_PORT=12016' "$@"
	RUN_ENV+=("HOLOCRON_SSH_TARGET=user@box.example")
	on ssh '*' 0
}

# make_dump KIND: writes a dump to $T/dump.sql for a stubbed download or ssh.
#   good     a complete dump (over 1 KiB, ends with MariaDB's trailer)
#   empty    zero bytes
#   small    ends with the trailer but is under 1 KiB
#   badtail  over 1 KiB but does not end with the trailer (a dump cut off mid-way)
make_dump() {
	case "$1" in
		good) cp "$TESTS_DIR/fixtures/good-dump.txt" "$T/dump.sql" ;;
		empty) : >"$T/dump.sql" ;;
		small) printf 'x
-- Dump completed on 2026-12-05
' >"$T/dump.sql" ;;
		badtail) { head -c 2000 /dev/zero | tr ' ' x; printf '
-- connection lost
'; } >"$T/dump.sql" ;;
		*) echo "make_dump: unknown kind $1" >&2 ;;
	esac
}

# stub_droplet_backup KIND [old]: the droplet's database dump (delete.sh/redeploy.sh)
# downloads as a KIND dump (see make_dump); "none" leaves no file at all and "old" backdates it.
stub_droplet_backup() {
	local kind=$1 how=${2:-copy}
	on doctl 'compute ssh-key get 123 --format=PublicKey --no-header' 0 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItest test@example
'
	on ssh '*root@203.0.113.7 mariadb-dump*' 0
	if [[ "$kind" == none ]]; then
		on scp '*root@203.0.113.7:/root/backup.sql *' 0
	else
		make_dump "$kind"
		on scp '*root@203.0.113.7:/root/backup.sql *' "$how:$T/dump.sql"
	fi
}

# make_backup NAME [KIND]: an encrypted backup (passphrase "pw") as
# games/APP/backups/NAME.sql.gpg; KIND is a make_dump kind (default good). Run the
# script with GPG_PASSPHRASE=pw.
make_backup() {
	local name=$1 dir="$OPS/games/$APP/backups"
	mkdir -p "$dir"
	make_dump "${2:-good}"
	gpg --batch --yes --pinentry-mode loopback --passphrase pw -c --output "$dir/$name.sql.gpg" "$T/dump.sql" 2>/dev/null
}

################################################################################
# running

# run_tests: runs every test_* function defined by the sourcing file.
run_tests() {
	local fn failed=0 passed=0 skipped=0 file
	file=$(basename "${BASH_SOURCE[1]}")
	for fn in $(declare -F | awk '{print $3}' | grep '^test_'); do
		local log
		log=$(
			(
				new_sandbox
				trap 'rm -rf "$T"' EXIT
				set +e
				"$fn"
				[[ ! -e "$T/failed" ]]
			) 2>&1
		)
		local status=$?
		if [[ "$log" == *"SKIP:"* && $status -eq 0 ]]; then
			skipped=$((skipped + 1))
			echo "  skip  ${fn#test_}  ($(grep -o 'SKIP:.*' <<<"$log" | head -1))"
		elif [[ $status -eq 0 ]]; then
			passed=$((passed + 1))
			echo "  ok    ${fn#test_}"
		else
			failed=$((failed + 1))
			echo "  FAIL  ${fn#test_}"
			[[ -z "$log" ]] || echo "$log"
		fi
	done
	echo "$file: $passed passed, $failed failed, $skipped skipped"
	[[ $failed -eq 0 ]]
}

# need TOOL: skip the rest of this test when the tool isn't installed.
need() {
	if ! have "$1"; then
		echo "SKIP: $1 is not installed"
		exit 0
	fi
}
