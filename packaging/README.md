# Holocron package (`gameshell-deploy` .deb)

Every release gets `gameshell-deploy_<version>_amd64.deb` next to the existing `gameshell-deploy-web-linux-amd64` and
`gameshell-deploy-scripts.tar.gz` assets (built by `release-web.yml` with `build-deb.sh`, installed and checked on the runner
by `test-deb.sh` before it is attached; CI runs the same two scripts on every pull request).
`.github/workflows/holocron-deploy.yml` (added once the box side is ready) then installs it on the Holocron after each successful **Auto Release** on `main`,
through the reusable `deploy-holocron.yml` in `kvgenius/KVG_Standards`.

## What the package installs

Exactly what the manual update procedure installs, all `root:root`:

- `/opt/holocron/gameshell-deploy/gameshell-deploy-web` (0755), the release binary
- `create.sh delete.sh redeploy.sh funnel.sh deploy.conf.template lib/ targets/ templates/` from the scripts tarball, in the same folder

## What it deliberately does not touch

It ships **no** systemd unit, **no** `start-with-vault.sh`, nothing under `/etc` and nothing under `/var/lib`. On the box those are
the Holocron repo's and the operator's: `/opt/holocron/gameshell-deploy/start-with-vault.sh`,
`/etc/systemd/system/holocron-gameshell-deploy.service`, `/etc/holocron/gameshell-deploy/infisical.env` and
`/var/lib/holocron-gameshell-deploy/`. `build-deb.sh` refuses a scripts tarball that contains anything else, and `test-deb.sh`
proves install, re-install and removal leave stand-ins for those files alone. The package does not restart the service: the deploy
workflow does that through `holocron-restart-service`.

## Rollback

`preinst` copies the folder that is about to be replaced to `/opt/holocron/gameshell-deploy.previous` (one copy; each upgrade
replaces it). To go back by hand on the Holocron:

```bash
sudo systemctl stop holocron-gameshell-deploy
sudo rsync -a --delete /opt/holocron/gameshell-deploy.previous/ /opt/holocron/gameshell-deploy/   # or cp -a if rsync is missing
sudo systemctl start holocron-gameshell-deploy
```

(dpkg still lists the newer version afterwards. Or install an older release's package:
`sudo apt install --allow-downgrades ./gameshell-deploy_<old>_amd64.deb`, then `sudo systemctl restart holocron-gameshell-deploy`.)
Reverting the bad commit on `main` also works: the normal push deploys the previous state again.

## Turning the auto-deploy off

Disable the workflow **Deploy to the Holocron** in the repo's Actions tab, or delete `.github/workflows/holocron-deploy.yml`.
The releases keep their `.deb`; the manual procedure (binary + tarball) still works.
