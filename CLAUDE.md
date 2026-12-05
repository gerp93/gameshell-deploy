# CLAUDE.md — gameshell-deploy

Guidance for working in this repository. This file is a **style guide first,
an architecture map second**. Match the surrounding code; do not introduce
new styles, formatters, or abstractions.

## What this is

Shared deployment tooling for [gameshell-framework](https://github.com/gerp93/gameshell-framework)
games (currently [card-judge](https://github.com/gerp93/card-judge),
[timeline-trivia](https://github.com/gerp93/timeline-trivia), and
[track-timeline](https://github.com/gerp93/track-timeline)). It is a
**control plane and artifact store**: you run its scripts from a checkout of
this repo, passing an app name (`./create.sh APP_NAME`); config and backups
for every game live in this repo too, under `games/APP_NAME/`. There is no
Go/JS/etc. code here besides `gui/` (see below) — just bash scripts, a
couple of templates, and docs.

**Exception:** `gui/` contains a self-contained Wails (Go) desktop app that wraps
`create.sh`/`delete.sh`/`redeploy.sh` for operators who prefer a GUI to the CLI — it is the one
place in this repo with non-bash code, has its own `go.mod`, and follows normal
Go/Wails conventions rather than the bash conventions below. It only adds
non-interactive flags to `create.sh`/`delete.sh`/`redeploy.sh` (see their headers; `redeploy.sh --check` is the query-only mode the GUI uses to nudge the operator when the branch has undeployed code, parsed from its `REDEPLOY_CHECK` lines); it never
hardcodes game-specific values, and it drives the scripts the same way the CLI
does — by app name, reading/writing `games/APP_NAME/deploy.conf`.
The desktop app is standalone by default; showing a saved deploy server's web UI in its
window is an optional extra (`gui/connection/`, see gui/README.md): a header
scope bar [This computer | deploy server...] over a user-managed list of deploy
servers (`servers` and `activeScope` in settings.json), the same component in the same
place in every scope. With no deploy server saved, "This computer" is the only scope;
once one is saved the server is the main place to deploy and "This computer" is a
hidden fallback, shown only while the `allowLocalFallback` setting (a checkbox in the
Deploy servers dialog, off by default) is on or for a `--local` run. That rule is
`localAllowed` in `gui/connection/shell.go` (tested there); the frontend only draws
`ConnectionInfo.localAllowed`. The app does not sync this computer's settings/backups
with the server's: the operator keeps them in step outside it (File Shuttle). The window is always the bundled UI: for a deploy server its page
is the server's own web UI in a sandboxed `<iframe>` under that bar
(`frontend/src/remoteApp.ts`), never injected into or navigated away from, so the bar
cannot be lost; the server must allow it (`-allow-desktop-app` in web mode, which
only adds the app's origins to `frame-ancestors`), and when it does not the window says
so and offers "Open in browser". Keep it that way: nothing
may contact or require a deploy server or Tailscale until the user picks one,
nothing is saved until they add one, and every deploy server's name and address
stays user-editable. The maintainer's own address is only a clearable suggestion
in the Add deploy server dialog, never a built-in one. A *deploy server* (where the
pipeline runs) is not a *deploy target* (where a game is installed, `TARGET` in
deploy.conf). User-visible text says "deploy server", never "Holocron" (the
`holocron` identifiers and the legacy `connection`/`holocronURL` settings keys it
migrates from keep their names).

`gui/` also holds a **headless web mode** (`gui/cmd/web`, `gui/web`, with the
shared logic in `gui/backend`): the same frontend and backend served over HTTP
so it can run as a service on a server with no display (built with plain `go
build`, no Wails/GTK). That is still the one place non-bash code lives — it
adds no deploy logic of its own and no game-specific values. Its rules (see
`gui/README.md`, "Web mode"): it listens on loopback and answers only
requests carrying an allowed `Tailscale-User-Login` (so it sits behind
`tailscale serve`, never Funnel); operator secrets come from its process
environment only and are never sent to the browser (no keyring, no typed
secrets); the ops dir and game names are pinned/validated server-side; and
`GAMESHELL_DEPLOY_HOME` / `-home` moves `games/` and `settings.json` to a data
directory, which is why `create.sh`/`delete.sh`/`redeploy.sh`/`funnel.sh` and
`targets/holocron.sh` read `GAMESHELL_DEPLOY_GAMES_DIR` (defaulting to
`$OPS_DIR/games`). Keep new frontend calls going through `gui/frontend/src/api.ts`
so both transports work, and keep anything that touches the host's desktop or
keychain behind the `desktop-only` class / `IS_WEB` check.

Target platform: **Digital Ocean** (`doctl` for both a MariaDB droplet and a
DO App Platform app), driven from a **Linux/macOS shell** (`bash`). GPG
encrypts database backups at rest.

## The "holocron" target (optional second target)

`deploy.conf` may set `TARGET=holocron` to run a game on the user's always-on home server (Docker, shared MariaDB container
from the Holocron repo, Tailscale Funnel for public access) instead of DigitalOcean. `create.sh`/`delete.sh`/`redeploy.sh`
dispatch to the target file right after loading the config: [targets/digitalocean.sh](targets/digitalocean.sh)
(`digitalocean_create`/`_delete`/`_redeploy`, the default when `TARGET` is unset) or [targets/holocron.sh](targets/holocron.sh)
(`holocron_create`/`_delete`/`_redeploy`); `funnel.sh` is the only thing that makes a game public. The entry scripts only parse
arguments, check the allowed-apps list and load `deploy.conf`; everything target-specific lives in the target file. Rules that
keep it safe:

- Each target file is self-contained and sourced only for its own target: nothing in `targets/holocron.sh` runs for a
  DigitalOcean game. Steps both targets and several scripts need go in `lib/`, once; don't copy a step into a target file, and
  don't merge the targets' own steps just because they look alike (the two paths differ in messages and in what they check, and
  `tests/` pins both).
- Same process/config/data split: no game names in `targets/holocron.sh`; per-game values (`HOLOCRON_HOST_PORT`,
  `HOLOCRON_FUNNEL_PORT`, ...) live in `deploy.conf`.
- The box's ssh address is never written in this repo (`HOLOCRON_SSH_TARGET` or `DEPLOY_TARGET` in
  `~/.config/kvguzzler/deploy.env`). Secrets (generated database password, extra API keys) go over ssh stdin or are generated on
  the box and never appear on a command line, in a log or in git.
- Every value that reaches a remote shell script is validated against a strict pattern in `hl_load` first. Remote scripts are
  sent as base64 (`hl_remote`), never as quoted one-liners.
- Never put Immich (port 2283) or housed (8080) behind a game's host port or Funnel; `hl_load` rejects those ports.
- The GUI drives this target through the same scripts (`gui/holocron/`, `gui/scriptrunner/holocron.go`): it only adds the target
  settings to the config form, passes `HOLOCRON_SSH_TARGET`/`HOLOCRON_SSH` as environment (WSL has no key for the box, so on Windows
  the scripts use `ssh.exe`), and reads state through `funnel.sh APP info`. Keep that line (`HOLOCRON_INFO`) stable.
- A decrypted backup never lands on this PC's disk: restore pipes `gpg -d` into `mariadb`, a dump is checked on the box and
  streamed through `gpg -c`. Keep the five dump checks and the final decrypt-and-check of the new `.gpg`.

## The process/config/data split (must not blur)

- **Process** (this repo, generic): `create.sh`, `delete.sh`, `redeploy.sh`,
  `lib/*.sh` (their shared steps, see below), `targets/digitalocean.sh` (the
  DigitalOcean steps the three run), `templates/setup.sh`,
  `templates/spec.yaml`. Fully generic — **no game
  names, no game-specific values, ever**. If you catch yourself hardcoding a
  game's name, env prefix, or port in these files, that value belongs in
  `games/APP_NAME/deploy.conf` instead.
- **Config** (this repo, per-game, tracked): `games/APP_NAME/deploy.conf`,
  copied from [deploy.conf.template](deploy.conf.template) — `APP_NAME`,
  `ENV_VAR_PREFIX`, `DB_NAME`, `HTTP_PORT`, `GIT_REPO`, optional `GIT_UPSTREAM`/
  `GIT_BRANCH`/`EXTRA_ENV_VARS`/droplet overrides, and `MAX_UPTIME_HOURS` (a
  GUI-only reminder threshold; `create.sh` ignores it). Only non-secret values
  live in `deploy.conf`, so it's safe to commit. `EXTRA_ENV_VARS` is a space- or
  comma-separated list of **names** (API keys, etc.) to copy from the
  operator's environment onto the DO app — never the values themselves. A
  leading `+` concatenates `ENV_VAR_PREFIX` (`+YT_API_KEY` with prefix
  `TRACK_TIMELINE` becomes `TRACK_TIMELINE_YT_API_KEY`); unmarked names are
  injected as-is. Space-separated lists must be quoted
  (`EXTRA_ENV_VARS="+A +B"`) so `source` does not treat later names as
  commands; commas (`+A,+B`) do not need quotes. The GUI quotes on save.
- **Data** (this repo, per-game, git-ignored): `games/APP_NAME/backups/`, a
  directory of GPG-encrypted database dumps (`*.sql.gpg`). The whole
  `backups/` directory is git-ignored (`games/*/backups/` in
  `.gitignore`) — encrypted dumps included, not just decrypted `*.sql` —
  because backups are operator-local working data, not shared tooling.
  Never commit a decrypted `*.sql` file regardless. The GUI also writes
  `games/APP_NAME/last-create.log` / `last-delete.log` / `last-redeploy.log` (git-ignored) so a
  failed deploy that leaves a droplet doesn't lose the script output when
  the Action tab flips to Teardown.
  `games/APP_NAME/deployed-to` (git-ignored) is the record of where the game
  actually is: one word, `digitalocean` or `holocron`, written by `create.sh`
  when a deploy finishes (whichever target `--target` or `TARGET` picked) and
  removed by `delete.sh`. `delete.sh`, `redeploy.sh`, `funnel.sh` and the GUI's
  status go by it ahead of `deploy.conf`'s `TARGET` (`gsd_resolve_target` in
  `lib/common.sh`, `DeployConf.DeployedTo` in `gui/deployconf`), which is only
  the default for the *next* deploy; a game with no record (deployed before it
  existed) falls back to `TARGET`. `create.sh` refuses to deploy a game that is
  recorded on the other target. Never write `TARGET` from a deploy.
- **Secrets** come from the operator's environment, never from a file:
  `DEPLOY_SQL_USER` / `DEPLOY_SQL_PASSWORD` (used to create the MariaDB user
  on the droplet). Per-game secrets like `CARD_JUDGE_SQL_PASSWORD` are
  runtime env vars on the DO App, injected by `create.sh` from the operator's
  `DEPLOY_SQL_*` values — never written to a tracked file. Additional
  per-game secrets named in `EXTRA_ENV_VARS` are copied the same way: the
  name lives in `deploy.conf`, the value is read from the environment at
  create time and written into the rendered app spec (not through `sed`,
  because values can contain the delimiters the SQL substitutions use).
  Don't hardcode a game's API key name into `create.sh`/`templates/spec.yaml`
  — that's what `EXTRA_ENV_VARS` is for. The GUI may optionally remember
  those values in the OS keyring (`gui/secrets`) when the operator checks
  "Remember secrets on this computer"; they still never land in
  `deploy.conf` or `settings.json`.
- **Pre-deploy key checks** (GUI only, optional): a `SECRET_CHECK_<NAME>` line
  in `deploy.conf` (named after the `EXTRA_ENV_VARS` entry without its `+`)
  gives an `https://` URL plus `|`-separated headers with `{KEY}` where the
  secret goes; `gui/secretcheck` GETs it before Deploy. Only a 400/401/403
  blocks (Deploy again overrides); rate limits/5xx/network errors just warn.
  The Config tab edits them per extra-env row: ticking "Enable key check"
  reveals a URL box, a headers box, and a "Key to test with" button that tries
  the unsaved values. Only enabled rows are saved (unticking drops the line)
  and validated (`secretcheck.ValidateSpec`). The Deploy tab has a single
  "Test all keys" button reporting Pass / Failed / Skipped per key (Skipped =
  no check enabled, or an empty field).
  At Deploy time the request comes from `deploy.conf` on disk, not from the
  frontend, and the key is redacted from any text shown. `create.sh` ignores
  these lines, and `deployconf.writeValue` quotes `&`/`|` so sourcing is safe.
  Nothing else needs a check: the GPG passphrase already fails in `create.sh`
  before any cloud resource exists, and the SQL user/password are chosen by
  the operator, not validated by anything external.
- **`GPG_PASSPHRASE`** (optional operator secret): backups are symmetric
  `gpg -c`/`gpg -d`, which normally prompts interactively via pinentry — fine
  for CLI use, but the GUI has no TTY for that. When set, `create.sh`/
  `delete.sh` pass it to gpg via `--batch --passphrase-fd` (never argv, never
  a file) instead of prompting; unset, both fall back to the interactive
  prompt exactly as before. Don't reintroduce a bare `gpg -c`/`gpg -d` call
  without this branch — it's the only thing keeping the GUI's fully
  non-interactive flow working.

`ENV_VAR_PREFIX` is the one value that has to match across repos: the game reads
its DB settings via `database.SetEnvVarPrefix(ENV_VAR_PREFIX)` in its own `main.go`
(gameshell-framework convention), and `create.sh` injects the DO app's env
vars using that same prefix (`${ENV_VAR_PREFIX}_SQL_HOST`, `_SQL_USER`, etc.).
Changing a game's `ENV_VAR_PREFIX` is a two-repo change.

`GIT_REPO`/`GIT_UPSTREAM` in `deploy.conf` are enough on their own to deploy
and fork-sync a game — DO App Platform clones `GIT_REPO` directly, and
`create.sh`'s fork-sync step fetches both remotes by URL into a throwaway
git dir. Neither needs a local checkout of the game repo anywhere in this
flow.

`GIT_BRANCH` is optional and selects the branch deployed (and fork-synced).
Left blank it resolves to the repo's own default branch, detected via
`git ls-remote --symref`. **Don't reintroduce a hardcoded `main`** — the
template used to carry `branch: main`, which silently deploys the wrong
branch for any repo whose default differs. It's also validated against the
remote before the droplet is created, so a typo fails before there are
cloud resources to clean up.

## Shared steps (`lib/`)

`lib/common.sh` holds the steps `create.sh`/`delete.sh`/`redeploy.sh` used to
copy-paste: the check for new commits on this checkout
(`gsd_check_checkout_freshness`), loading `deploy.conf` (`gsd_load_config`) and
the two gpg calls (`gsd_gpg_encrypt`/`gsd_gpg_decrypt`, the only place `gpg` is
called for the DigitalOcean path, so the `GPG_PASSPHRASE` branch below can't be
skipped). `lib/backup.sh` has the droplet-backup steps `delete.sh` and
`redeploy.sh` share (finding the local ssh identity, the dump over ssh, the
five dump checks) and `lib/git.sh` the branch resolution and fork sync
`create.sh` and `redeploy.sh` share. Files in `lib/` are sourced, never run; they define functions and do
nothing else, and know no game. A new shared step goes there, not into another
copy. A new folder of scripts must also be added to the lists that package
them (`auto-release.yml`, `cut-release.yml`, `ci.yml`, `release-web.yml`,
`packaging/build-deb.sh`, `packaging/test-deb.sh`) and to the sandbox the tests
copy (`tests/lib.sh`).

## Bash conventions (match these exactly)

- `#!/usr/bin/env bash` + `set -e` at the top of every script; a banner
  comment block (`###...`) explaining usage and the two env-var groups
  (operator secrets vs. `deploy.conf` values) precedes the code.
- Section dividers are `###`-lines (80 `#` chars) with a one-line comment
  underneath, not inline comments scattered through the logic.
- Required `deploy.conf` values are validated with bash's `:` + `${VAR:?msg}`
  idiom right after sourcing it (`: "${APP_NAME:?deploy.conf must set APP_NAME}"`),
  not hand-rolled `if [ -z ... ]` checks.
- Optional values get a `${VAR:-default}` fallback assigned once, near the
  required-value checks.
- `doctl ... --format=X --no-header | grep "$NAME" | cut -d ' ' -f 1` is the
  standing pattern for looking up a resource ID/IP by name — keep using it
  rather than switching to `--output json` + `jq` (this repo has no `jq`
  dependency; don't add one for a single lookup).
- Every destructive or slow step prints a `----...----` divider + a short
  present-participle status line ("Creating Droplet...", "Restoring
  Database...") before it runs, and a past-tense confirmation ("Droplet
  Created") after. Keep new steps consistent with that narration style.
- Long-running `doctl` calls poll with a bounded retry loop
  (`DONE_CHECKS_REMAINING`, `SSH_WAIT_REMAINING` style: decrement, `sleep`,
  bail with a clear message at zero) rather than an unbounded `while true`.
- Tracked templates (`templates/*.sh`, `templates/*.yaml`) are **never
  mutated in place** — `create.sh` renders them into `mktemp` files with
  `sed`, and a `trap 'rm -f ...' EXIT` cleans them up. If you add a new
  templated file, follow this same render-to-tempfile-then-clean-up pattern.
- Template placeholders are `REPLACE_<NAME>` (e.g. `REPLACE_APP_NAME`,
  `REPLACE_GIT_REPO`), substituted via `sed -e "s/REPLACE_X/${X}/g"`.
  **Use `sed`'s `|` delimiter (`s|REPLACE_GIT_REPO|${GIT_REPO}|g`), not `/`,
  for any value that can itself contain a `/`** (repo paths, URLs) — a `/`
  delimiter silently breaks on those values instead of erroring, which is
  exactly the kind of bug that only surfaces at deploy time. This bit us once
  with `GIT_REPO` (`owner/name`); don't reintroduce it elsewhere.
- Backup-file validation in `delete.sh` is defense-in-depth, not decoration:
  it checks the dump exists, is non-empty, was written in the last minute,
  is above a minimum size, and ends with MariaDB's `-- Dump completed on `
  trailer before it's trusted and GPG-encrypted. Keep all five checks if you
  touch that block — each one catches a different failure mode (SSH hiccup,
  disk full, truncated transfer, wrong DB name, mid-dump crash).
  The block lives in `lib/backup.sh` (`gsd_validate_dump`, `gsd_do_fetch_dump`),
  shared by `delete.sh` and `redeploy.sh`, so a change belongs there once.
- `mariadb-dump` output is piped through `sed -e 's/DEFINER[ ]*=[ ]*[^*]*\*/\*/'`
  to strip `DEFINER=` clauses before the file is trusted — restoring a dump
  with a stale `DEFINER` onto a fresh droplet (no matching MariaDB user yet)
  fails; strip it at backup time, not restore time.

## CRLF safety (`.gitattributes`)

These scripts run on Linux (droplet user-data via `doctl`, SSH'd commands).
`.gitattributes` forces `*.sh`, `*.yaml`, and `deploy.conf` to LF regardless
of the checking-out platform so a Windows checkout never introduces CRLF that
breaks a shebang or a heredoc on the droplet. If you add a new script or
templated text file that ends up running on the droplet, add it to
`.gitattributes` too.

## Versioning

**This repo's version tracks the scripts/GUI, not any game.** Each
consuming game repo has its own version (own `version_bump.sh`, own README
version line) — the point of the split was per-repo independence, so this
repo is never tagged in lockstep with a game's release, and a game version
bump is never a reason to cut one here. That's the "not centralized"
part — it doesn't mean this repo goes unversioned, and it does have its own
release process (below). Don't couple the two without discussing it first.

**Releases follow the [gerp93/KVG_Standards](https://github.com/gerp93/KVG_Standards)
desktop-GUI convention: both an automatic and a manual path, not one or the
other.** [`auto-release.yml`](.github/workflows/auto-release.yml) bumps a
patch version and ships a release on every push to the default branch —
this is the default, always-on path, per KVG_Standards. If you need a
deliberately chosen version instead, run the "Cut Release" workflow from
the Actions tab (pick the branch/ref, type a version like `1.2.3`; optionally `platforms`,
default `windows,linux,macos`, to leave one out when its runner is stuck) — see
[cut-release.yml](.github/workflows/cut-release.yml). Both call
KVG_Standards' `release-go-gui.yml` reusable workflow to actually build and
publish the GUI for Windows/Linux/macOS. After that job, each workflow also
calls [release-web.yml](.github/workflows/release-web.yml), which builds the
headless web binary for linux/amd64 (plain Go, no Wails) and attaches
`gameshell-deploy-web-linux-amd64`, `gameshell-deploy-scripts.tar.gz` and their
`.sha256` files to the same release (KVG_Standards' workflow only builds the
Wails desktop app). The `web` job runs even if a desktop platform's job was cancelled (it only needs the version/tag job to have succeeded and the release to exist); to attach the web assets to an existing release by hand, run `gh workflow run release-web.yml -f version=vX.Y.Z`. Since `auto-release.yml` bumps on
*every* push regardless of what changed, a change with no real code diff
(e.g. picking up an updated KVG_Standards workflow) should add a dated
entry to [VERSION_BUMP.md](VERSION_BUMP.md) instead of an empty commit, so
the triggering push has a real, reviewable diff.

## Verify changes

`gui/` has Go tests (`go test` over every package except the Wails root one, which
needs GTK on Linux) and a frontend typecheck/build (`npm run build` in
`gui/frontend`). The bash scripts have their own suite: `./tests/run.sh` (in WSL on
Windows; see [tests/README.md](tests/README.md)) runs the real scripts against
stand-ins for `doctl`/`ssh`/`git` and checks the calls they make, the files they
render and each way they stop. [ci.yml](.github/workflows/ci.yml) runs all of it on
every pull request. Run the script tests after any change to the scripts, and add or
update a test for the behavior you change. They cannot show how DigitalOcean or the
Holocron box really respond, so also:
- Read `targets/digitalocean.sh` (`digitalocean_create`/`_delete`) end-to-end after any `sed`/template change
  — a broken placeholder substitution fails silently (produces a spec with a
  literal `REPLACE_X` in it) rather than erroring. (The tests catch a leftover
  `REPLACE_` token in the rendered spec and setup script.)
- If you can safely afford it, an actual `create.sh`/`delete.sh` run against
  a throwaway `deploy.conf` is the real test — this tooling's failure mode is
  "half-created cloud resources," so prefer verifying against a real (if
  disposable) DO account over trusting the stubbed tests alone.
