#!/usr/bin/env bash
###############################################################################
# Installs the gameshell-deploy .deb on THIS machine (a throwaway CI runner, never
# the Holocron) and checks what it does and, just as important, what it leaves alone:
#
#   sudo-capable shell:  packaging/test-deb.sh DEB VERSION
#
# It pre-creates stand-ins for the box's own files (the vault wrapper, the
# infisical.env, the service state) and fails if install, re-install or removal
# touches any of them.
###############################################################################
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: $0 DEB VERSION" >&2; exit 2; }
DEB="$(realpath "$1")"; VERSION="$2"; VER="${VERSION#v}"
D=/opt/holocron/gameshell-deploy
fail() { echo "FAIL: $*" >&2; exit 1; }

###############################################################################
# The package's metadata and file list
###############################################################################
[ "$(dpkg-deb -f "$DEB" Package)" = gameshell-deploy ] || fail "Package field is not gameshell-deploy"
[ "$(dpkg-deb -f "$DEB" Version)" = "$VER" ] || fail "Version field is not $VER"
[ "$(dpkg-deb -f "$DEB" Architecture)" = amd64 ] || fail "Architecture is not amd64"
LISTING="$(dpkg-deb -c "$DEB")"
echo "$LISTING"
while IFS= read -r p; do
  case "$p" in
    ''|opt/|opt/holocron/|opt/holocron/gameshell-deploy|opt/holocron/gameshell-deploy/*) ;;
    *) fail "the package ships a path outside $D: $p" ;;
  esac
  case "$p" in */start-with-vault.sh|*.service|*infisical.env) fail "the package ships a file that belongs to the box: $p" ;; esac
done < <(printf '%s
' "$LISTING" | awk '{print $6}' | sed 's|^\./||')
printf '%s
' "$LISTING" | grep -q " \./opt/holocron/gameshell-deploy/gameshell-deploy-web$" || fail "binary missing from the package"

###############################################################################
# Stand-ins for the box's own files
###############################################################################
sudo mkdir -p "$D" /etc/holocron/gameshell-deploy /var/lib/holocron-gameshell-deploy
sudo chown root:root "$D"; sudo chmod 0755 "$D"   # as on the box
echo "wrapper-stand-in" | sudo tee "$D/start-with-vault.sh" >/dev/null
echo "env-stand-in" | sudo tee /etc/holocron/gameshell-deploy/infisical.env >/dev/null
echo "state-stand-in" | sudo tee /var/lib/holocron-gameshell-deploy/settings.json >/dev/null
echo "old-binary" | sudo tee "$D/gameshell-deploy-web" >/dev/null
sudo chmod 0755 "$D/gameshell-deploy-web"

box_files_untouched() {
  [ "$(sudo cat "$D/start-with-vault.sh")" = wrapper-stand-in ] || fail "start-with-vault.sh was changed or removed ($1)"
  [ "$(sudo cat /etc/holocron/gameshell-deploy/infisical.env)" = env-stand-in ] || fail "infisical.env was changed or removed ($1)"
  [ "$(sudo cat /var/lib/holocron-gameshell-deploy/settings.json)" = state-stand-in ] || fail "service state was changed or removed ($1)"
}

###############################################################################
# Install over an existing manual install
###############################################################################
sudo dpkg -i "$DEB"
[ "$(stat -c '%U:%G %a' "$D/gameshell-deploy-web")" = "root:root 755" ] || fail "binary is not root:root 0755"
[ "$(stat -c '%U:%G %a' "$D")" = "root:root 755" ] || fail "$D is not root:root 0755 (is $(stat -c "%U:%G %a" "$D"))"
for f in create.sh delete.sh redeploy.sh funnel.sh; do
  [ "$(stat -c '%U:%G %a' "$D/$f")" = "root:root 755" ] || fail "$f is not root:root 0755"
done
[ -f "$D/deploy.conf.template" ] && [ -d "$D/lib" ] && [ -d "$D/targets" ] && [ -d "$D/templates" ] || fail "scripts, lib, targets or templates missing"
OUT="$("$D/gameshell-deploy-web" -version)"
case "$OUT" in *"$VER"*) ;; *) fail "installed binary reports '$OUT', expected $VER" ;; esac
box_files_untouched "install"
[ "$(sudo cat "$D.previous/gameshell-deploy-web")" = old-binary ] || fail "the previous install was not kept in $D.previous"

###############################################################################
# Re-install (an upgrade) and removal
###############################################################################
sudo dpkg -i "$DEB"
box_files_untouched "re-install"
[ -f "$D.previous/start-with-vault.sh" ] || fail "rollback copy lost the wrapper"
sudo dpkg -r gameshell-deploy
[ ! -e "$D/gameshell-deploy-web" ] || fail "binary still there after remove"
box_files_untouched "remove"

###############################################################################
# Clean up the stand-ins
###############################################################################
sudo dpkg -P gameshell-deploy
sudo rm -rf "$D" "$D.previous" /etc/holocron/gameshell-deploy /var/lib/holocron-gameshell-deploy
echo "OK: package installs the expected files and leaves the box's files alone"
