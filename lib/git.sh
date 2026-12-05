#!/usr/bin/env bash
################################################################################
# Shared by create.sh and redeploy.sh: resolving which branch of the game repo
# is deployed, and keeping a fork in step with its upstream. Sourced, never run;
# defines functions only and knows no game. Per-game values come from deploy.conf
# (GIT_REPO, GIT_UPSTREAM, GIT_BRANCH).
################################################################################

################################################################################
# resolve the branch to deploy
#
# GIT_BRANCH is optional. Left blank it resolves to the repo's own default
# branch — the old card-judge-only script hardcoded "main" here, which silently
# deploys the wrong branch for any repo whose default is something else. A
# configured branch is validated against the remote, so a typo fails here and
# not after there is a droplet to clean up.
#
# Needs GIT_REPO, GIT_REPO_URL, GIT_BRANCH and APP_NAME_ARG; sets GIT_BRANCH.

gsd_resolve_branch() {
	echo "----------------------------------------"
	if [[ -z "$GIT_BRANCH" ]]; then
		GIT_BRANCH=$(git ls-remote --symref "$GIT_REPO_URL" HEAD | sed -n 's#^ref: refs/heads/\(.*\)\tHEAD$#\1#p')
		: "${GIT_BRANCH:?could not determine the default branch of $GIT_REPO — set GIT_BRANCH in deploy.conf}"
		echo "Deploying Branch: $GIT_BRANCH (default branch of $GIT_REPO)"
	else
		if ! git ls-remote --exit-code --heads "$GIT_REPO_URL" "$GIT_BRANCH" >/dev/null 2>&1; then
			echo "Branch not found in $GIT_REPO: $GIT_BRANCH"
			echo "Fix GIT_BRANCH in games/$APP_NAME_ARG/deploy.conf (leave it blank to use the repo's default branch)."
			exit 1
		fi
		echo "Deploying Branch: $GIT_BRANCH (from deploy.conf)"
	fi
}

################################################################################
# sync fork with upstream
#
# gsd_sync_fork WORK_DIR
#   WORK_DIR is an empty git repo (git init) that the caller made and removes:
#   GIT_REPO/GIT_UPSTREAM are just "owner/name" strings, and no local checkout
#   of the game repo exists anywhere in this flow, so the two remotes are
#   synced directly through a throwaway git dir rather than cd-ing into a
#   checkout. Needs GIT_REPO, GIT_UPSTREAM, GIT_REPO_URL, GIT_BRANCH, AUTO_YES.
#   Syncs the branch being deployed: syncing one branch while deploying
#   another would push commits nobody is about to run, and leave the deployed
#   branch stale.

gsd_sync_fork() {
	GIT_UPSTREAM_URL="https://github.com/$GIT_UPSTREAM.git"
	(
		cd "$1"
		git fetch -q "$GIT_REPO_URL" "$GIT_BRANCH":origin-head
		git fetch -q "$GIT_UPSTREAM_URL" "$GIT_BRANCH":upstream-head

		COMMITS_TO_PUSH=$(git log origin-head..upstream-head --oneline)
		if [[ -z "$COMMITS_TO_PUSH" ]]; then
			echo "Fork is up to date with upstream."
		else
			echo "The following commits will be pushed from $GIT_UPSTREAM to $GIT_REPO:"
			echo "$COMMITS_TO_PUSH"
			if [[ "$AUTO_YES" -eq 1 ]]; then
				echo "Auto-confirming push (--yes)"
				git push "$GIT_REPO_URL" upstream-head:"$GIT_BRANCH"
			else
				read -p "Do you want to continue with the push? (y/N): " CONFIRM_PUSH
				if [[ "$CONFIRM_PUSH" =~ ^[Yy]$ ]]; then
					git push "$GIT_REPO_URL" upstream-head:"$GIT_BRANCH"
				else
					echo "Push cancelled by user. Exiting script."
					exit 1
				fi
			fi
			echo "Fork Synced"
		fi
	)
}
