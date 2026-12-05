# gameshell-deploy GUI

A desktop app (Wails, Go) that wraps `create.sh`/`delete.sh` for operators
who prefer clicking a button over running them from a terminal. See the
`gui/` exception noted in [../CLAUDE.md](../CLAUDE.md) — this is the one
non-bash corner of the repo.

It does not reimplement any deploy logic: it shells out to the tracked
`create.sh`/`delete.sh` in the same checkout it's running from (auto-detected
from its own location — see `app.go`'s `GetOpsDir`), using their
`--ssh-key`/`--tier`/`--yes`/`--backup` flags to drive them non-interactively,
and streams their real stdout/stderr into a log pane. The SSH key dropdowns
on Deploy and Teardown call `create.sh --list-ssh-keys` (see
`scriptrunner.ListSSHKeys`) so they only offer DigitalOcean keys that also
exist on this computer — a key that lives only on another PC cannot be
selected by accident. The deploy panel's tier picker is likewise not
reimplemented in Go — it calls
`create.sh APP_NAME --list-tiers` (see `scriptrunner.ListAvailableTiers`) to
run the same region-availability check create.sh itself runs before
deploying, so the two never drift apart on which tiers are actually
sellable in the configured region.

## Download

Prebuilt Windows, Linux, and macOS releases are published under
[Releases](https://github.com/gerp93/gameshell-deploy/releases) — download
the archive for your OS, extract it, and run `gameshell-deploy-gui`
(`.exe` on Windows) from wherever you extracted it. It needs the other
files in that archive alongside it: `create.sh`, `templates/`,
`deploy.conf.template`, `games/`. No Go/Node/Wails install needed to run it, only to build it
yourself (see below). New releases are built by
[`../.github/workflows/auto-release.yml`](../.github/workflows/auto-release.yml)
on every push to the default branch, or on demand via
[`../.github/workflows/cut-release.yml`](../.github/workflows/cut-release.yml)
— both call KVG_Standards'
[`release-go-gui.yml`](https://github.com/gerp93/KVG_Standards/blob/main/.github/workflows/release-go-gui.yml)
to do the actual build. On Linux/macOS you'll likely need to mark the
binary executable first: `chmod +x gameshell-deploy-gui`.

## Prerequisites

- Go 1.25+, Node 18+, and the [Wails CLI](https://wails.io/docs/gettingstarted/installation)
  (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`).
- Everything `create.sh`/`delete.sh` themselves need: `doctl` (authenticated),
  `gpg`, `ssh`/`scp`, `git`. The app's Preflight panel checks for these at startup,
  and also probes each game's `GIT_REPO`/`GIT_UPSTREAM` (and `GIT_BRANCH`) with the
  same `git ls-remote` create.sh uses, so an unreachable repo or typo'd branch shows
  up before a deploy.
  The header's "DO this month" readout (`doctl balance get`) is account-wide and
  needs a token with billing access; without it the readout just shows n/a.
- **On Windows**: [WSL](https://learn.microsoft.com/windows/wsl/install) with
  `doctl`/`gpg`/`ssh` installed inside it — the app shells every script
  invocation through `wsl.exe`.

## Development

```bash
cd gui
wails dev
```

## Building

```bash
cd gui
wails build
```

Produces a native binary under `gui/build/bin/`.

## The window at a glance

The same layout serves the desktop app, a browser and the installed phone app
(PWA):

- **Header** — the brand, then the scope bar (desktop app only: *Deploy from*
  This computer / a deploy server; "fallback" marks this computer once a server
  is saved, and the active server shows a green/red connection dot), then the
  theme, version, update check and the **Settings** button (gear).
- **Games list** — the Digital Ocean spend on top, then every game with a status
  dot (green up, red over its limit or half-deployed, pulsing while a script
  runs) and **New** to add one. At its foot, a **Settings** list with one row per
  page and its state: *Prerequisites* (All checks pass / N issues), and in the
  web UI *Server secrets* and *Cleanup reaper* (its mode), then *App*.
- **The selected game** — name, status and uptime, *Open app*, and a ⋯ menu
  (Rename folder, Delete game). Then two tabs: **Deploy/Manage** (Redeploy or
  Tear down for a deployed game, plus Internet access for a home-server game) and
  **Config**. Each form is a stack of titled cards with its main button in a bar
  that stays at the bottom of the screen.
- **Settings** sheet — those pages under tabs (Checks, Secrets, Reaper, App);
  each Settings row opens its own page, the gear the last one shown. A failing
  tool-wide check also shows as a banner above the selected game, since it
  blocks every deploy button.

Values that a Deploy can change (*Deploy to*, *Region*) carry a **From
deploy.conf** tag, or an override tag with a *Use saved* link. *Region* is for
that deploy only; *Deploy to* switches `TARGET` in deploy.conf once the deploy
succeeds, so the status, Redeploy and Tear down follow where the game went. Each secret field shows where its value came from (**Environment**,
**Keychain**, **Typed**), has a show/hide button, and offers *Environment
variable / OS keychain* when the two hold different values.

On a phone the list and the game are two screens: picking a game opens it, and
the back button (or the system back gesture) returns to the list. The header and
the action bar respect the notch and home indicator.

## Theming

`frontend/src/themes.css` is vendored from
[VisualAssault](https://github.com/gerp93/VisualAssault)'s
`packages/css/themes.css` at a pinned tag (see that file's header comment
for the current one and the token-name mapping). To bump it after a new
VisualAssault tag:

```bash
cd gui
node scripts/update-visual-assault-css.mjs v0.X.Y
```

This only regenerates the vendored block below the marker comment in
`themes.css`; the "Default" light/dark palette above it is this app's own
and is never touched. See KVG_Standards'
[themes-versioning.md](https://github.com/gerp93/KVG_Standards/blob/main/themes-versioning.md).

## Redeploying and the "new code available" notice

For a deployed game the Action tab is labelled **Manage** and offers
**Redeploy** (above Teardown). It runs `redeploy.sh`: sync the fork, back up
the live database, then have App Platform build and roll out the latest commit
of the branch — the database droplet is never touched. Redeploying doesn't
need new code; the panel works any time the game has a deployed app.

The app also checks proactively. When a game is selected, every 10 minutes,
and when the window regains focus, it runs `redeploy.sh APP_NAME --check`
(read-only: a `doctl apps get` plus a `git ls-remote`, and a fetch only when the
branch has moved). If the branch has commits that aren't deployed, a banner
appears above the tabs ("New code available on main: 3 new commits…") with a
**Review & redeploy** button; **Dismiss** hides it until an even newer commit.
Only the selected game is checked, not every game in the sidebar.

If those new commits add destructive SQL (`DROP`, `DELETE`, `UPDATE`,
`TRUNCATE`, `MODIFY`/`CHANGE`), the panel lists the lines and requires ticking
"I've reviewed these SQL changes" before Redeploy enables — the GUI always runs
the script with `--yes`, so this is where that warning is answered. As with
Deploy and Teardown, the run's settings (repo, branch, commit range, backup,
SSH key, secrets as ✓ set / ✗ not set…) are shown above the log.

## Games on the home server (the "holocron" target)

A game's **Config** tab has a **TARGET** choice: Digital Ocean (the default) or
**Home server**. Choosing the home server swaps the droplet fields for
`HOLOCRON_HOST_PORT`, `HOLOCRON_FUNNEL_PORT`, `HOLOCRON_BIND`, `HOLOCRON_CPUS`
and `HOLOCRON_MEMORY` (see `targets/holocron.sh`). The **Deploy** tab shows the
same choice, preselected from the saved one, so you can deploy somewhere else
for just that run (it passes `create.sh --target=` and never writes
`deploy.conf`). It checks that `HOLOCRON_HOST_PORT` is set and the home server
answers over ssh before it lets you deploy there. The **Manage** tab (status,
Redeploy, Teardown) still follows the *saved* target, so set TARGET in Config
and save if you want to manage a deployment made with the override. For a
game saved for the home server:

- **Deploy** asks only for the extra API keys and the GPG passphrase (no ssh
  key, region, price tier or SQL user: the box makes its own database
  password). It builds the game on the home server and restores the newest
  `backups/*.gpg`.
- **Manage** has the same **Redeploy** and **Teardown**, plus an **Internet
  access (Tailscale Funnel)** panel: a new game is private, and **Turn on
  Funnel** (which asks first) is the only way the GUI makes one public.
- The sidebar tag and header work as for Digital Ocean games, read from the
  box (the database counts as the "droplet", the container as the "app").
  A home server that can't be reached shows **unknown**, not "down".
- **Prerequisites** gets a per-game "Home server (ssh)" check, so a switched-off
  box never blocks Digital Ocean games.
- The scripts run in WSL on Windows, and WSL has no key for the box, so the GUI
  has them use the **Windows OpenSSH client** (`ssh.exe`, with this PC's own
  keys and agent). The box's address is never stored by the GUI or in the repo:
  it is `HOLOCRON_SSH_TARGET` or `DEPLOY_TARGET` in
  `~/.config/kvguzzler/deploy.env` on this computer, passed to the scripts as
  environment.

## Status tags and uptime

Each game in the sidebar has a second line: **deployed**, **down**, or
**partial** (only the app or only the droplet exists — a deploy or teardown
that didn't finish, still billed), plus how long it has been up
(`deployed · 3h 12m`). While a script is running for the game, the tag and the
pill in the game header say **deploying…**, **redeploying…**, or **tearing
down…** instead of what Digital Ocean reports mid-job.

The uptime comes from Digital Ocean, not from anything the GUI remembers: the
earlier of the droplet's and the app's creation time (`doctl ... list -o json`).
So it is right for a game deployed from the CLI or another computer, and a
redeploy doesn't reset it. All games' tags come from one pair of `doctl` calls,
refreshed at startup, every 5 minutes, when the window regains focus, and after
a run finishes.

Set `MAX_UPTIME_HOURS` in a game's `deploy.conf` (Config tab; blank = no limit)
and the tag and header turn red with "over your Nh limit" once it has been up
longer. It is a reminder only — the GUI never tears anything down, and it can
only nudge you while it is open.

## Running on its own, or showing a deploy server's web UI

The desktop app works completely on its own, and that is how it starts: it runs
the deploy scripts on this computer and deploys to DigitalOcean, or to any host
you configure (see the home-server target in [../README.md](../README.md)). No
deploy server, no Tailscale and no web service are involved, and **nothing is
contacted or stored for a deploy server until you ask for it**. A fresh install,
and every install from before this option existed, stays on "this computer" until
you save a deploy server.

Optionally the same window can instead show the web UI of a **deploy server**,
for example one on a home server reached over Tailscale (see "Web mode" below).
You can save any number of deploy servers and switch between them, a bit like
choosing a scope. This is the way File Shuttle's desktop app can show its hub's
page.

**Once a deploy server is saved, it is the main place to deploy and this
computer is only a fallback.** The point is one set of configs: the deploy
server's `games/*/deploy.conf` and encrypted backups. So with at least one deploy
server saved, **This computer is hidden from the scope bar** and the app opens on
the last-used deploy server (else the first), and deploys happen there. A
checkbox in the Deploy servers dialog, **Also allow deploying from this computer
(fallback)** (off by default), brings **This computer** back next to the servers,
working exactly as it does with no server. Ticking it is on you to keep safe:
this computer's settings and backups are separate from the deploy server's, and
the app does **not** sync them. Keep them in step yourself (for example with
File Shuttle) before deploying from here. Removing the last deploy server
restores the standalone app (This computer shown again, and the checkbox starts
over at off for the next deploy server).

**A deploy server is not a deploy target.** A *deploy server* is a machine that
runs gameshell-deploy's web UI and the deploy scripts for you: where the
pipeline runs. A *deploy target* (`TARGET` in a game's `deploy.conf`:
DigitalOcean, or the "home server" target, `targets/holocron.sh`) is where the
game gets installed. They are independent: a game can be deployed from one deploy
server (or from this computer) to DigitalOcean or to some other host.

- **The scope switcher.** The header always shows where the pipeline is running,
  as a segmented switch: **[ Deploy server A | Deploy server B ]**, plus
  **This computer** at the front while it is shown (no deploy server saved, or the
  fallback checkbox ticked, see above), the current one highlighted. Click a
  segment to switch; the choice is remembered, so the next launch opens the same
  way. With no deploy server saved there is just **This computer** and an **Add
  deploy server…** segment. With
  many deploy servers (more than three) or a narrow window the same choices are a
  drop-down, ending in **Add deploy server…** and **Manage deploy servers…**. A
  gear button next to the switch opens the same list.
- **Adding a deploy server.** **Add deploy server…** asks for a name and the web
  UI's address and connects at once. The name is optional: it defaults to the
  address's host name. The first time, the dialog is pre-filled with the
  maintainer's example (name `Holocron`, address
  `https://holocron.taila417da.ts.net:8101`), which only works on his tailnet:
  **Clear** empties both fields, and **Add and connect** stays off until there is
  an address. Names are unique (ignoring case) and can't be "This computer"; an
  address can only be saved once.
- **Managing deploy servers.** **Manage deploy servers…** (gear, drop-down, or
  **Deploy server → Manage deploy servers…** in the menu bar) lists the saved
  deploy servers with **Edit deploy server…** (name and address) and **Remove
  deploy server** (asks twice), and the **Also allow deploying from this computer
  (fallback)** checkbox. Removing the one the window was set to moves it to
  another saved deploy server, or back to this computer when none is left.
- **What is stored.** Only what you add: `settings.json` gets a `servers` list
  (each with a stable `id`, a `name` and a `url`), `activeScope` (`local`, or a
  deploy server's id), `lastServer` (the deploy server last used, so the app can
  open on it while this computer is hidden) and `allowLocalFallback` (the
  checkbox, absent while off), never anything secret. A fresh install has none and
  stays on "this computer"; nothing is stored or contacted until you add a deploy
  server, and none is contacted until you pick it. An existing file from v0.1.37
  (which had one, as `connection` and `holocronURL`) is converted on the first
  change: that address becomes a saved deploy server named after its host,
  selected if the window was connected to it.
- **One bar, the same everywhere.** The window is always this app's own page, and
  the scope switcher is its header: the same bar, in the same place, on this
  computer and on a deploy server. On this computer the rest of the page is the
  deploy tool. On a deploy server the rest of the page is **that server's own web
  UI, in a frame under the bar**. Nothing is injected into the server's page, so
  there is nothing to fail: the bar belongs to this app, and the way back is one
  click away whatever the server's page does. The header also has the other
  controls that make sense for what is shown (on a deploy server: **Open in
  browser** instead of the data folder and spend badge).
- **Extra ways back** (the bar is the main one). While This computer is shown they
  go straight to it; while a deploy server hides it they offer it as the fallback
  (after a confirm, which ticks the checkbox), so a deploy server that is down
  never locks you out:
  1. **Ctrl+Shift+L**, a native shortcut the window handles itself, even while the
     keyboard is inside the server's frame. With This computer hidden it asks
     "Use this computer as a fallback?" in a native dialog.
  2. **Deploy server → This computer** in the menu bar (or **Use this computer as
     fallback…** while it is hidden; the saved deploy servers are listed below it,
     the current one checked, then **Manage deploy servers…** and **Reload /
     reconnect**, Ctrl+R). **Help → Getting back…** shows these steps.
  3. **The title bar** names the deploy server and, while This computer is shown,
     says "Ctrl+Shift+L = this computer".
  4. **Start the app with `--local`** (for example `gameshell-deploy-gui.exe
     --local`, or a shortcut whose target ends in ` --local`). It starts on this
     computer for that run, shown in the bar even while it is hidden, without
     ticking the checkbox; the next start follows the rule above again.
  5. **Edit the settings file** with the app closed: remove the `activeScope`
     line from `settings.json` (Windows `%APPDATA%\gameshell-deploy-gui\`,
     macOS `~/Library/Application Support/gameshell-deploy-gui/`, Linux
     `~/.config/gameshell-deploy-gui/`).
- **What the window does.** It checks that the chosen deploy server answers (a
  plain GET, no cookies or credentials) **and** that it allows being shown in a
  frame, then shows its page in the frame. The frame is as tight as still works:
  `sandbox="allow-scripts allow-same-origin"` (no forms, popups, modals or
  navigating the app's page; a frame without `allow-forms` never fires a form's
  `submit` event, so the page's Config **Save** is a plain button, not a submit
  button — keep it that way), no permissions but the clipboard (the log pane's
  Copy button), no referrer, and the app page's own Content-Security-Policy
  (`frame-src` the server's origin only) means a link inside it cannot take the
  frame anywhere else. The page is the deploy server's own and gets none of this
  app's Go methods (Wails drops bridge messages from any origin but the app's
  own, and a frame does not even get `window.go`). The deploy server decides who
  may use it, from the Tailscale identity. Scrolling and sizing are the page's
  own: the frame fills the window below the bar.
- **Links that leave the server.** A framed page cannot open your browser, and
  the app cannot see inside it. A deploy server that is this app's version asks
  the app to open such links (for example a game's address after a deploy) and
  the app hands any http(s) address to the default browser. A page that does not
  (an older deploy server) simply does nothing when such a link is clicked, and
  **Open in browser** in the header opens the whole page there.
- **The deploy server must allow it.** The web server forbids being framed unless
  it is started with `-allow-desktop-app` (see "Web mode"), which adds this app's
  origins (`http://wails.localhost`, `wails://wails`) to its `frame-ancestors`
  and nothing else. **A deploy server that has not been updated and restarted that
  way cannot be shown in the window**: instead of a blank frame the window says
  so ("<name> can't be shown inside this app yet", naming the header that
  forbids it) and offers **Open in browser**, **Try again now** and **This
  computer** (while This computer is hidden: **Use this computer as fallback**).
- **When the deploy server cannot be reached** the window shows
  "Can't reach the deploy server <its name>" below the bar, tries again every 15
  seconds, and has **Try again now** and **This computer**, or, while a deploy
  server hides This computer, **Use this computer as fallback**: one click and a
  confirm that explains the settings and backups must match the deploy server's,
  then it ticks the checkbox and opens This computer. The address is
  corrected with the gear next to the bar. It never shows a copy of the deploy
  server's screens.

How it works: `connection/` (no Wails, tested in CI) holds the deploy server list
and its rules (`servers.go`), the active scope and its settings, the address
rules, the reachability and framing check (`connection.go`, `frame.go`) and the
middleware that tells the start page what it may frame (`shell.go`). `main.go`
puts that middleware in front of the bundled UI; `connection.go` has the menu and
title and the bound `GetConnection`/`SelectScope`/`AddServer`/`UpdateServer`/
`RemoveServer`/`SetLocalFallback`/`CheckServer`. The rule for whether This
computer is shown (`localAllowed`) lives in `connection/shell.go`, is tested there
and reaches the frontend as `ConnectionInfo.localAllowed`. The frontend starts in `frontend/src/main.ts`, which
loads either `localApp.ts` (the deploy tool, so a deploy server's window never
runs anything on this computer) or `remoteApp.ts` (the frame and its status
panels); both build their header with `appHeader.ts`, whose scope bar is
`connectionSwitcher.ts`. Showing the server's own page in a frame, rather than
driving the bundled UI's HTTP mode (`frontend/src/api.ts`) against it, is
deliberate: a bundled page calling another origin would need CORS and credentials
on the server, and the server's own page is what is tested and released with it.

## Web mode (headless, for a server)

The same app also runs with no display, as a small web server you open in a
browser, including a phone. It is a separate binary, `cmd/web`, built with
plain `go build` (no Wails, GTK or webkit, CGO off), so it cross-compiles and
runs on a bare Linux server. It serves the same `frontend/` and calls the same
`backend/` Go code as the desktop app; only the transport differs (see
`frontend/src/api.ts`: Wails bindings on desktop, `POST api/<Method>` and a
Server-Sent Events stream in the browser).

The server, not the browser, is the record of what is running. Every window on
it (a phone, a laptop browser, the desktop app showing it) sees the same thing:
a run announces itself with a `run:start` event (with its non-secret "Run
settings"), and a page that connects fresh, or reconnects after the server
restarted, first gets a `runs:snapshot` event holding each game's latest
deploy, teardown and redeploy: whether it is running, its log so far and how it
ended (`web/hub.go`). That history is kept in memory only, so it is gone after
a restart; the log of the last run of each kind is still in
`games/APP/last-*.log`.

Each release publishes `gameshell-deploy-web-linux-amd64` (+ `.sha256`), and
`gameshell-deploy-scripts.tar.gz` (+ `.sha256`) with the scripts it drives
(`create.sh`, `delete.sh`, `redeploy.sh`, `funnel.sh`, `targets/`, `templates/`,
`deploy.conf.template`) for a server that does not clone this repo. To build it
yourself:

```bash
cd gui/frontend && npm ci && npm run build   # the binary embeds frontend/dist
cd .. && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o gameshell-deploy-web-linux-amd64 ./cmd/web
```

```bash
GAMESHELL_DEPLOY_ALLOWED_LOGINS=you@example.com \
GAMESHELL_DEPLOY_HOME=/var/lib/gameshell-deploy \
  ./gameshell-deploy-web-linux-amd64 -ops-dir /opt/gameshell-deploy
```

| Flag | Environment variable | Meaning |
|---|---|---|
| `-listen` | `GAMESHELL_DEPLOY_LISTEN` | Address to listen on. Default `127.0.0.1:8101`. |
| `-allowed-logins` | `GAMESHELL_DEPLOY_ALLOWED_LOGINS` | **Required.** Comma-separated Tailscale logins allowed in. |
| `-allow-non-loopback` | `GAMESHELL_DEPLOY_ALLOW_NON_LOOPBACK=1` | Permit a non-loopback `-listen`. Off by default; see below. |
| `-allow-desktop-app` | `GAMESHELL_DEPLOY_ALLOW_DESKTOP_APP=1` | Let the desktop app show this UI in a frame under its scope bar. Off by default: the UI then forbids framing altogether (`X-Frame-Options: DENY`, `frame-ancestors 'none'`). On, `frame-ancestors` lists the app's origins (`http://wails.localhost`, `wails://wails`) and nothing else, and `X-Frame-Options` is left out (it cannot name an origin). Access is unchanged: the Tailscale login check still decides who gets in. Needed before the desktop app can show this server. |
| `-ops-dir` | `GAMESHELL_DEPLOY_OPS_DIR` | Folder with `create.sh`, `templates/`, `deploy.conf.template`. Default: found above the executable. |
| `-home` | `GAMESHELL_DEPLOY_HOME` | Data folder: `games/` (deploy.conf, backups, last-run logs) and `settings.json`. Default: `games/` inside `-ops-dir`, settings in the user config dir. |
| `-version` | | Print the version and exit. |

**Access.** The server is meant to sit behind [`tailscale serve`](https://tailscale.com/kb/1242/tailscale-serve)
(tailnet only, never Funnel), which authenticates the caller and passes their
login in the `Tailscale-User-Login` header. Every request must carry an
allowed login, or it is refused with 403 (`/healthz` aside, which answers `ok`
and nothing else). It binds to loopback, and refuses any other address unless
`-allow-non-loopback` is given: on a non-loopback address anything that can
reach the port can forge that header, so only do that on a network that is
already trusted. Other websites cannot drive it from a browser: calls are
`POST` with `Content-Type: application/json` only, a cross-origin `Origin` or
`Sec-Fetch-Site` is refused, and no CORS header is ever sent. Request logs hold
the method, path, status and login, never a body or query string.

```bash
tailscale serve --bg --https=443 http://127.0.0.1:8101
```

**Secrets come from the process environment, never from the browser.**
`DEPLOY_SQL_USER`, `DEPLOY_SQL_PASSWORD`, `GPG_PASSPHRASE`, each game's
`EXTRA_ENV_VARS` names, the DigitalOcean token for `doctl`, and
`HOLOCRON_SSH_TARGET` are read by the server (and the scripts it starts) from
its own environment; a systemd unit can fill that with, say,
`infisical run -- gameshell-deploy-web-linux-amd64`. The browser is only told
whether each name is set (each secret shows "Set" or "Not set" with the place
to edit it, no input field; the place is `GAMESHELL_DEPLOY_SECRETS_SOURCE`);
values are never sent to it, and a run ignores any secret the
browser supplies and uses the environment's instead. Extra secrets are limited
to the names the game's own `deploy.conf` declares. The OS-keychain "Remember
secrets" feature, "Open data folder" / "Open backups folder" and "Check for
Updates" are hidden: the server has no keychain, no desktop and no self-update
(install a new release over it). A script's output has its secret values
blanked as a second line of defence.

**Data.** `-home` moves everything that changes (`games/`, `settings.json`) out
of the install folder. The server tells the scripts where `games/` went through
`GAMESHELL_DEPLOY_GAMES_DIR`, which `create.sh`, `delete.sh`, `redeploy.sh` and
`funnel.sh` honor (unset, they look in `games/` beside themselves, as before).
It writes only there, so a unit can use `ProtectSystem=strict` with
`ReadWritePaths=` that folder. On Windows the scripts run inside WSL, which does
not see that variable, so `-home` is for Linux servers.

**Installing as a service.** Download `gameshell-deploy-web-linux-amd64` and
`gameshell-deploy-scripts.tar.gz` from the release, check them against the
`.sha256` files, `chmod +x` the binary (rename it, e.g. to `gameshell-deploy-web`,
if you like; its name does not matter), and unpack the tarball next to it. The
server needs, and only needs:

| Setting | Required | Value |
|---|---|---|
| `GAMESHELL_DEPLOY_ALLOWED_LOGINS` | yes | Tailscale logins allowed in, comma-separated (e.g. `you@example.com`). Not a secret; fine in the unit. |
| `GAMESHELL_DEPLOY_LISTEN` / `-listen` | no | Default `127.0.0.1:8101`. Leave it: `tailscale serve` forwards to it. |
| `GAMESHELL_DEPLOY_OPS_DIR` / `-ops-dir` | no | The folder with `create.sh` etc. Default: the executable's folder (or above), so unpacking next to the binary needs nothing. |
| `GAMESHELL_DEPLOY_HOME` / `-home` | recommended | Writable state folder (`games/`, `settings.json`), e.g. `/var/lib/gameshell-deploy`. It is created if missing. |
| `DEPLOY_SQL_USER`, `DEPLOY_SQL_PASSWORD` | for DigitalOcean deploys | Database user for the new droplet's MariaDB. |
| `GPG_PASSPHRASE` | for backups | Encrypts/decrypts the database backups. |
| each game's `EXTRA_ENV_VARS` names | per game | e.g. `MYGAME_YT_API_KEY` for `EXTRA_ENV_VARS=+YT_API_KEY` with `ENV_VAR_PREFIX=MYGAME`. |
| `GAMESHELL_DEPLOY_SECRETS_PATH` | no | Where each secret sits in that store, as a prefix (e.g. `gameshell/prod`); the page shows every secret as `Set — gameshell/prod/DEPLOY_SQL_USER` so you can find it. Not a secret. Without it the page shows `GAMESHELL_DEPLOY_SECRETS_SOURCE` beside each one. |
| `GAMESHELL_DEPLOY_SECRETS_SOURCE` | no | Plain words saying where the secrets above live (e.g. `Infisical vault: project gameshell, environment prod, path /`), shown beside each secret so you know where to edit it. Not a secret. With it set, the page also gets a **Reload secrets** button: the secrets are read once at startup, so it makes the server exit non-zero (refused while a deploy/redeploy/teardown runs, and no new run can start from then on) for a supervisor with `Restart=on-failure` to start it again. |
| `DIGITALOCEAN_ACCESS_TOKEN` | for DigitalOcean games | What `doctl` reads (the server runs `doctl` itself). |
| `HOLOCRON_SSH_TARGET` | for home-server games | `user@host` the scripts ssh to. |
| `GAMESHELL_DEPLOY_REAPER` | no | `off`, `report` or `delete`. **Default `report`.** See "The DigitalOcean reaper" below. |
| `GAMESHELL_DEPLOY_REAPER_INTERVAL` | no | How often a pass runs. Default `15m`; anything under `5m` (or not a duration) is ignored with a warning and the default is used. |
| `GAMESHELL_DEPLOY_REAPER_MAX_AGE` | no | A droplet older than this is reaped. Default `3h`; anything under `30m` (or not a duration) is ignored with a warning and the default is used. |

| `GAMESHELL_DEPLOY_ALLOWED_APPS` | no | Replaces the allowed-apps list (`templates/allowed-apps`: `card-judge`, `timeline-trivia`, `track-timeline`), comma or space separated. See "Allowed apps". |
| `GAMESHELL_DEPLOY_REAPER_SSH_KEY`, `GAMESHELL_DEPLOY_REAPER_BACKUP_COPY_DIR` | no | Where the reaper ssh's from and an optional second place for its database backups. See "Database backups before deletion". |

Everything marked as a secret goes in the process environment, not in the
unit file or `deploy.conf`. Start it as, for example,
`infisical run <your usual flags> -- /opt/gameshell-deploy/gameshell-deploy-web`,
so the variables above arrive in its environment (the scripts inherit them). The
tools the scripts use (`bash`, `git`, `gpg`, `ssh`/`scp`, `sed`, `jq`, and `doctl` for
DigitalOcean games) must be on the service's `PATH`; the Prerequisites list (Settings → Checks) in
the page shows what is missing. Then:

```bash
tailscale serve --bg --https=8101 http://127.0.0.1:8101   # tailnet only; never "funnel"
```

A unit for `/opt/gameshell-deploy` with state in `/var/lib/gameshell-deploy`:

```ini
[Unit]
After=network-online.target
Wants=network-online.target

[Service]
User=gameshell-deploy
Environment=GAMESHELL_DEPLOY_ALLOWED_LOGINS=you@example.com
Environment=GAMESHELL_DEPLOY_HOME=/var/lib/gameshell-deploy
ExecStart=/usr/bin/infisical run -- /opt/gameshell-deploy/gameshell-deploy-web -ops-dir /opt/gameshell-deploy
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/gameshell-deploy
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

(`/healthz` answers `ok` without a login, for a liveness check. Add whatever
Infisical authentication the box already uses to the `infisical run` line or the
unit's environment; that is outside this app.)

### Allowed apps (which apps may be deployed)

Only the apps on an **allowed-apps list** can be deployed, redeployed, torn down
or put on Funnel. The shipped list is [`templates/allowed-apps`](../templates/allowed-apps):
`card-judge`, `timeline-trivia` and `track-timeline`. It is the one place the
list lives (the scripts hold no app names), and it is enforced in two layers that
read the same list:

- **The scripts** (`create.sh`, `redeploy.sh`, `delete.sh`, `funnel.sh`, through
  `templates/allowlist.sh`) refuse any other `APP_NAME` before they do anything
  (before even the git checks, and before `games/<name>/deploy.conf` is sourced,
  which runs it as shell code), and again for the `APP_NAME` inside `deploy.conf`.
  So running them by hand, or from another caller, is covered too.
- **The Go backend** (package `allowlist`) refuses the same names at every entry
  point that starts a script, on the desktop app and the web server alike. In the
  web server it also refuses them anywhere a game name becomes a path or a script
  argument (reading or writing `deploy.conf`, rename, delete, status, backups, ...), and
  the sidebar lists only the allowed folders.

Names must match exactly: lowercase letters, digits and dashes. Case, spaces, path
pieces (`../x`, `a/b`), and anything else odd are refused. A missing, empty or
unreadable list refuses everything.

The operator can replace the list without editing the file by setting
`GAMESHELL_DEPLOY_ALLOWED_APPS` (comma or space separated) in the process
environment, for example in the systemd unit; it applies to the web server and to
the scripts it starts. The list never comes from a browser request. The web
server reads it once at startup, so restart it after changing either.

**Refusals are logged.** Every refused request is one JSON line with the time, the
entry point (`RunCreate`, `DeleteGame`, ...), the requested name (made printable and
cut to 80 characters) and the Tailscale login that asked, written to the service log
and to the reaper's `reaper.log`, and listed under "Refused requests" in the web
panel. Never a request body or a secret. Refusals by a script run by hand are
printed to that script's stderr only.

### The DigitalOcean reaper (web server only)

> **WARNING: in `delete` mode this destroys data, on purpose.** It deletes
> **every droplet in the DigitalOcean account older than the max age (3 hours),
> whatever created it** (no tag or name filter), together with the volumes
> attached to it and the reserved IPs assigned to it. A game deployed by
> `create.sh` keeps its MariaDB **on the `<app>-database` droplet itself**. For an
> allowed app's database droplet the reaper takes an encrypted backup first and
> **keeps the droplet if that backup fails** (see below); for any other droplet
> (shown as `unknown`) **there is no backup**, and it is destroyed with whatever
> is on it. Only use `delete` if nothing in the account should live past that age.

The headless web server runs a background reaper for throwaway deployments.
The desktop app never runs one. Settings (all environment variables, see the table above):

| `GAMESHELL_DEPLOY_REAPER` | What it does |
|---|---|
| unset / `report` | **Default.** Each pass lists what it *would* delete and deletes nothing. It takes no backups and does not touch any droplet. |
| `off` | No passes. |
| `delete` | Really deletes. Never the default; switching to it is a deliberate change of the unit file, after you have read the report. An unknown value behaves as `report` and logs a warning. |

**How a pass works.** The first pass runs about a minute after the server starts,
then one every 15 minutes (never two at once; the page's **Run a pass now**
button runs one on demand, in the configured mode). A pass:

1. Lists all droplets, volumes and reserved IPs with `doctl ... --output json`
   (which pages through the whole account), using `DIGITALOCEAN_ACCESS_TOKEN` from
   the server's environment. The token is only read by `doctl` from the
   environment: it is never in a command line, a log line, an error message or
   the UI. With no token the pass is skipped with a log line. If any listing
   fails, the pass is abandoned and nothing is deleted.
2. Selects droplets whose age (now minus `created_at`) is **over** the max age. A
   droplet whose `created_at` cannot be read is skipped.
3. Names the app of each: `create.sh` calls the database droplet `<app>-database`
   and sets nothing else that identifies it (no tags), so a droplet named exactly
   `<app>-database` with `<app>` on the allowed-apps list belongs to that app, and
   everything else is **`unknown`**. Unknown droplets are still listed as
   would-delete (everything over the max age goes), but flagged, with the note
   "no backup: unknown app".
4. From that same listing, plans the volumes attached to a selected droplet and
   the reserved IPs assigned to it. A volume or reserved IP that is not attached
   or assigned to a selected droplet is **never touched**, however old; nor is a
   volume that is also attached to a droplet that is not being reaped.
5. If more than **10 droplets** match, it deletes **nothing** and logs the cap
   loudly (report mode still lists them).
6. In `delete` mode, per droplet: for an allowed app's database droplet, **back up
   the database first** (below); then delete the droplet, wait until it is gone
   from the listing (up to 5 minutes), re-read the account, and only then delete
   its still-detached volumes and release its reserved IPs. If the droplet will not
   delete or does not disappear, its volumes and IPs are left alone. One failure
   never stops the other droplets.

App Platform apps, databases, domains, firewalls, snapshots and everything else
are never touched. (Only IPv4 reserved IPs are handled.)

**Database backups before deletion.** The database is MariaDB on the droplet. The
reaper takes the same dump `delete.sh` does (`mariadb-dump --order-by-primary DB`
over ssh as root, `DEFINER` clauses stripped by the same `sed`), with `DB_NAME` from
`games/<app>/deploy.conf`, and applies `delete.sh`'s checks: the dump is not empty,
the file was written in the last minute, it is at least 1 KiB, and it ends with
MariaDB's `-- Dump completed on ` trailer. It is encrypted the way `delete.sh` does
(symmetric `gpg -c`, passphrase from `GPG_PASSPHRASE` on file descriptor 3, never
argv or a file) and stored as `games/<app>/backups/<time>_backup_<app>.sql.gpg` in
the state folder, where `create.sh` restores from. Differences from `delete.sh`,
all to keep a database off the disk in the clear: the dump is streamed straight into gpg (no
plaintext file here, and no `/root/backup.sql` and `scp`), and the encrypted file is
decrypted again and compared with the dump before it is trusted. If anything fails
(no `GPG_PASSPHRASE`, no key, ssh, dump, a check, gpg, the copy), the droplet **and its volumes and IPs are
left alone**, the entry is `backup-failed`, the panel flags it in red and it is
tried again on every later pass. Where each backup went (paths and size, never contents)
is logged as a `backup` entry. `delete.sh` checks and the content of a dump are
never printed. Note an empty database whose dump is under 1 KiB counts as "too
small" and keeps its droplet: tear that one down by hand.

| Setting | Meaning |
|---|---|
| `GPG_PASSPHRASE` | Required for backups (the same secret the deploys use). |
| `GAMESHELL_DEPLOY_REAPER_SSH_KEY` | The ssh key authorized on the droplets. Default `$HOME/.ssh/id_ed25519` (the service user's). It must be a key attached to the droplet at creation. |
| `GAMESHELL_DEPLOY_REAPER_BACKUP_COPY_DIR` | Optional. A second place for each backup (`<dir>/<app>/<file>`), checked by size. A failed copy counts as a failed backup. The service must be able to write there (see the note on `ReadWritePaths` below). |

**Offsite copy.** On the Holocron the backups land in the state folder
(`/var/lib/holocron-gameshell-deploy/games/<app>/backups/`). The nightly IDrive run
(04:30) backs up only what is in its backup set, and that set is held encrypted by
IDrive's own menu, so it cannot be read from a file; what the successful runs of
2 December 2026 and the two before actually uploaded included
`/srv/bulk/housed-backups`, `/srv/bulk/infisical-backups`, `/etc/housed` and the
Immich folders, and nothing from the gameshell-deploy state folder. The service
user cannot write to any of those folders (they belong to other users, or to
root with mode 0700). So, by default, the backups are **in the state folder only**,
not offsite. To cover them without widening the sandbox, add
`/var/lib/holocron-gameshell-deploy/games` to the IDrive backup set (menu 1,
"Edit backup set"; IDrive runs as root, which can read the state folder). Only the owner can
do that, as it is a menu behind the IDrive sign-in. Alternatively, set
`GAMESHELL_DEPLOY_REAPER_BACKUP_COPY_DIR` to a folder the IDrive set already
covers *and* add that folder to the unit's `ReadWritePaths=` (and make it writable
by the service user): a deliberate one-line change to the unit, not made here.

**Log.** Every would-delete, deletion, failure, skip and backup is one JSON line, written
to the service log (prefixed `reaper:`) and appended to `reaper.log` in the state
folder (`-home`, else next to `settings.json`), rotating at 1 MiB with two old files kept.
Fields: `time`, `mode`, `type` (`droplet`, `volume`, `reserved_ip`, `backup`, `refusal`, or `pass` for
an event about the pass itself, such as a cap hit or a skipped pass), `name`
(the IP for a reserved IP), `id`, `age`, `region`, `app` (the allowed app or `unknown`),
`outcome` (`would-delete`, `deleted`, `failed`, `skipped`, `backed-up`, `backup-failed`,
`refused`), `error` (if any, with any secret removed), `note` (for example where a backup
went, or "no backup: unknown app"; in report mode, where a backup *would* go) and, for a volume or
reserved IP, `droplet` (the droplet it belonged to). A volume's `age` is its own;
a reserved IP's is its droplet's. The page shows a **DigitalOcean reaper** panel
(web only, not rendered in the desktop app) with the mode, last and next run, the apps
allowed, the last pass's list with an `app` column (`unknown` in red), a banner when a backup failed,
the newest log entries and the refused requests.

**Suggested rollout:** leave it on the default for a few days, read the panel/log
(`journalctl -u <unit>` or `reaper.log`) until the would-delete lists are only what you
expect and the notes say a backup would be taken (not that it would fail), then set
`Environment=GAMESHELL_DEPLOY_REAPER=delete` in the unit and restart.

**Installing it as an app.** The page ships a web app manifest and icons, so
over https (which `tailscale serve` provides) the browser can install it with
no service worker: Edge or Chrome, menu → "Install" / "Apps" → "Install this site
as an app" (or open it in a standalone window with
`msedge --app=https://<host>.<tailnet>.ts.net:8101/`); on an iPhone, Share → "Add
to Home Screen". The icons are generated glyphs under `frontend/public/`.

## Self-update

Wired via KVG_Standards'
[`packages/go/kvgupdate`](https://github.com/gerp93/KVG_Standards/tree/main/packages/go/kvgupdate)
(`App.CheckForUpdate`/`App.ApplyUpdate` in `backend/backend.go`, a "Check for Updates"
button in the header). Not yet verified end-to-end against a real tagged
release, and the running build currently has no way to know its own
version (see `appVersion`'s doc comment in `main.go`) — until
`release-go-gui.yml` is updated to stamp a version into the binary at
build time, `CheckForUpdate` will always report "up to date."

## Layout

- `backend/` — the application logic both front ends call (the methods the
  frontend invokes); `Options.Web` switches on the browser-facing rules
  (pinned ops dir, checked game names, secrets from the environment only).
- `web/` + `cmd/web/` — the headless web server (see "Web mode" above);
  `frontend/embed.go` embeds the built frontend into it.
- `connection/` — "this computer" or "show a deploy server's web UI": the saved
  deploy servers and active scope in `settings.json`, the reachability and
  framing check, and the start page's headers (wired to Wails in `connection.go`;
  see "Running on its own, or showing a deploy server's web UI" above).
- `reaper/` — the DigitalOcean reaper (web server only; see "The DigitalOcean
  reaper"): config from the environment, the planner, a `doctl` wrapper, the
  JSON log and the pass loop, all behind a small `Cloud` interface so the tests
  use a fake.
- `paths/` — where `games/` lives (beside the scripts, or `-home`).
- `holocron/` — finds the home server's ssh target and works out the
  environment the scripts need to reach it (Windows `ssh.exe` under WSL).
- `platform/` — OS-specific command building (native on macOS/Linux, via
  `wsl.exe` on Windows); everything else in this app is OS-agnostic.
- `scriptrunner/` — invokes `create.sh`/`delete.sh`/`redeploy.sh` and streams
  their output; `redeploycheck.go` runs `redeploy.sh --check` and parses it;
  `holocron.go` asks `funnel.sh` for a home-server game's state and runs Funnel.
- `deployconf/` — reads/writes a game's `games/APP_NAME/deploy.conf` without
  disturbing its comments.
- `preflight/` — checks doctl/gpg/ssh (and WSL, on Windows) are present.
- `settings/` — persists the last-used app name, UI theme, and the
  "remember secrets" preference (never the secrets themselves) outside
  the repo tree. The ops dir is never persisted — it's re-detected
  from the running executable's location every startup.
- `secrets/` — optional OS-keyring storage for SQL/API/GPG values the
  operator opted to remember (Windows Credential Manager, macOS Keychain,
  Linux Secret Service). Not the repo, not settings.json, not deploy.conf.
- `frontend/` — the UI (plain TypeScript + Vite, no framework).
