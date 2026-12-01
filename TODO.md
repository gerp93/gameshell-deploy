# TODO

This app's own backlog of future features and fixes — not a KVG_Standards
compliance checklist (see [KVG_Standards](https://github.com/gerp93/KVG_Standards)
and its `REPO_SCOPE.md` entry for that). Just what's not built yet.

## Features

- Home-server (holocron) games in the GUI: the Config tab, Deploy, Manage, sidebar status, a per-game ssh check and a Funnel panel are
  done (see gui/README.md). Not done: the Funnel panel cannot yet say whether the two Tailscale admin-console switches are on before it
  tries; and `tailscale funnel ... off` / the `funnel.sh info` URL parsing have only been checked against the CLI's help, not on a
  machine with Funnel enabled.
- `./funnel.sh` could also set `tailscale serve` for a tailnet-only HTTPS address.

- Home-server target for any server: `targets/holocron.sh` takes any SSH-reachable Debian box with Docker (the address comes from
  `HOLOCRON_SSH_TARGET` or `DEPLOY_TARGET`, never from this repo), but it expects the shared MariaDB container
  `gameshell_mariadb` on the Docker network `gameshell-db` and the `/etc/holocron/games` layout that the Holocron repo's
  `bootstrap.sh` creates, and fails with a clear "box is not ready" message without them. Someone without that repo would need a
  self-contained bootstrap for those (or a way to point the script at their own database). Also the default env-file path
  `~/.config/kvguzzler/deploy.env` is named for another app (overridable with `HOLOCRON_ENV_FILE`).
- Desktop Holocron mode: Linux/macOS builds use the same code but the link guard's address is untested there (it is written for
  WebView2's `http://wails.localhost`); no tray icon (Wails 2 has none).

## Fixes

-
