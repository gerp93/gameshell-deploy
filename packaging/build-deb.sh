#!/usr/bin/env bash
###############################################################################
# Builds the gameshell-deploy .deb for the Holocron from the release's own
# assets (the web binary and the scripts tarball), so the package carries
# exactly what the manual install procedure installs:
#
#   packaging/build-deb.sh VERSION BINARY SCRIPTS_TGZ OUT_DIR
#
#   VERSION      the release tag, e.g. v1.2.3 (the package version is 1.2.3)
#   BINARY       the gameshell-deploy-web-linux-amd64 file
#   SCRIPTS_TGZ  gameshell-deploy-scripts.tar.gz
#   OUT_DIR      the .deb is written here as gameshell-deploy_<version>_amd64.deb
#
# What it installs (all root:root): /opt/holocron/gameshell-deploy/gameshell-deploy-web
# (0755) and the tarball's contents under /opt/holocron/gameshell-deploy/. It ships
# NO systemd unit, NO start-with-vault.sh, nothing under /etc and nothing under
# /var/lib: those belong to the box (Holocron repo), not to this package.
# The only maintainer script is packaging/debian/preinst (saves a rollback copy).
# Restarting the service is done by the deploy workflow, not by the package.
###############################################################################
set -euo pipefail

###############################################################################
# Arguments
###############################################################################
[ $# -eq 4 ] || { echo "usage: $0 VERSION BINARY SCRIPTS_TGZ OUT_DIR" >&2; exit 2; }
VERSION="$1"; BINARY="$2"; TGZ="$3"; OUT_DIR="$4"
VER="${VERSION#v}"
[[ "$VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "version must look like 1.2.3 or v1.2.3, got '$VERSION'" >&2; exit 1; }
[ -f "$BINARY" ] || { echo "binary not found: $BINARY" >&2; exit 1; }
[ -f "$TGZ" ] || { echo "scripts tarball not found: $TGZ" >&2; exit 1; }

PKG=gameshell-deploy
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEST=/opt/holocron/gameshell-deploy

###############################################################################
# The tarball may contain only what the manual procedure extracts
###############################################################################
EXPECTED_TOP='^(create\.sh|delete\.sh|redeploy\.sh|funnel\.sh|deploy\.conf\.template|lib|targets|templates)(/|$)'
while IFS= read -r entry; do
  case "$entry" in /*|*..*) echo "scripts tarball has an unsafe path: $entry" >&2; exit 1 ;; esac
  [[ "$entry" =~ $EXPECTED_TOP ]] || { echo "scripts tarball has an unexpected entry: $entry" >&2; exit 1; }
done < <(tar -tzf "$TGZ")
if tar -tvzf "$TGZ" | grep -q '^[lh]'; then
  echo "scripts tarball contains links; refusing" >&2; exit 1
fi

###############################################################################
# Assemble the package tree
###############################################################################
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
ROOT="$WORK/${PKG}_${VER}_amd64"
mkdir -p "$ROOT$DEST" "$ROOT/DEBIAN"

install -m 0755 "$BINARY" "$ROOT$DEST/gameshell-deploy-web"
tar -xzf "$TGZ" -C "$ROOT$DEST" --no-same-owner --no-same-permissions
find "$ROOT" -type d -exec chmod 0755 {} +
# Files keep their executable bit (the scripts are 0755 in git); nobody gets write access.
find "$ROOT$DEST" -type f ! -perm -u+x -exec chmod 0644 {} +
find "$ROOT$DEST" -type f -perm -u+x -exec chmod 0755 {} +

install -m 0755 "$HERE/debian/preinst" "$ROOT/DEBIAN/preinst"

SIZE_KB="$(du -sk --exclude=DEBIAN "$ROOT" | cut -f1)"
{
  echo "Package: $PKG"
  echo "Version: $VER"
  echo "Section: admin"
  echo "Priority: optional"
  echo "Architecture: amd64"
  echo "Installed-Size: $SIZE_KB"
  echo "Maintainer: gerp93 <gerp93@users.noreply.github.com>"
  echo "Homepage: https://github.com/kvgenius/gameshell-deploy"
  echo "Description: gameshell-deploy web server and deploy scripts for the Holocron"
  echo " The headless web front end and the scripts it drives, installed under"
  echo " /opt/holocron/gameshell-deploy. The systemd unit, the vault wrapper and the"
  echo " service's state belong to the box and are not part of this package."
} > "$ROOT/DEBIAN/control"

###############################################################################
# Build
###############################################################################
mkdir -p "$OUT_DIR"
dpkg-deb --build --root-owner-group "$ROOT" "$OUT_DIR/${PKG}_${VER}_amd64.deb"
echo "Built $OUT_DIR/${PKG}_${VER}_amd64.deb"
