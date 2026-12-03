#!/usr/bin/env bash
################################################################################
# Sourced by create.sh, redeploy.sh, delete.sh and funnel.sh (not run on its own):
# refuses an APP_NAME that is not on the allowed-apps list, so a hand-run script
# or any other caller is covered the same as the web server (which applies the same
# list in Go, package gui/allowlist; a test checks the two agree).
#
# The list is, in order of precedence:
#   1. $GAMESHELL_DEPLOY_ALLOWED_APPS, comma/space separated, set by the operator;
#   2. templates/allowed-apps next to the scripts (the shipped default).
# Names must be exact: lowercase letters, digits and dashes. Anything else in the
# list is ignored, so a missing or garbled list refuses everything (fails closed).
# OPS_DIR must be set by the caller.
################################################################################

# Prints the allowed names, one per line.
gsd_allowed_apps() {
	{
		if [[ -n "${GAMESHELL_DEPLOY_ALLOWED_APPS:-}" ]]; then
			printf '%s\n' "$GAMESHELL_DEPLOY_ALLOWED_APPS" | tr ', \t' '\n\n\n'
		elif [[ -f "$OPS_DIR/templates/allowed-apps" ]]; then
			sed -e 's/#.*//' "$OPS_DIR/templates/allowed-apps"
		fi
	} | tr -d '\r' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' | grep -E '^[a-z0-9][a-z0-9-]{0,39}$' || true
}

# Exits 1 (the whole script) unless $1 is exactly one of the allowed names.
# Case, whitespace and path tricks never match: it is a literal string compare.
gsd_require_allowed_app() {
	local name="$1" entry
	while IFS= read -r entry; do
		if [[ -n "$entry" && "$entry" == "$name" ]]; then
			return 0
		fi
	done < <(gsd_allowed_apps)
	printf 'Refusing: %q is not on the allowed-apps list (%s).\n' "$name" "$(gsd_allowed_apps | paste -sd' ' -)" >&2
	echo "The list is templates/allowed-apps, or \$GAMESHELL_DEPLOY_ALLOWED_APPS set by the operator on the server." >&2
	exit 1
}
