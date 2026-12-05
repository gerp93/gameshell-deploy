#!/usr/bin/env bash
################################################################################
# Runs the script tests: ./tests/run.sh [FILE_PATTERN]
#
# These pin down what create.sh / delete.sh / redeploy.sh / funnel.sh and
# targets/holocron.sh do today, against stand-ins for doctl, ssh and friends
# (tests/stubs/stub), so a refactor that changes behavior shows up as a failure.
# Needs bash, git, gpg and jq (jq-dependent tests skip without it); on Windows run it in
# WSL, which is also what the GUI runs the scripts with. See tests/README.md.
################################################################################

set -u
cd "$(dirname "$0")" || exit 1

pattern="${1:-}"
status=0
ran=0
for file in test_*${pattern}*.sh; do
	[[ -f "$file" ]] || continue
	ran=$((ran + 1))
	echo "$file"
	bash "$file" || status=1
done
if [[ "$ran" -eq 0 ]]; then
	echo "no test files match [$pattern]"
	exit 1
fi
exit "$status"
