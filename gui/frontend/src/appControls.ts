import { checkForUpdate, applyUpdate, getVersion } from "./api";

// The app-level controls of the header, the same on this computer and on a
// deploy server: which build this is, and the update check.
export function createAppControls(): { versionLabel: HTMLElement; updateButton: HTMLButtonElement } {
  // See app.go's CheckForUpdate/ApplyUpdate — not yet verified end-to-end
  // against a real tagged release, and always reports "up to date" until
  // release-go-gui.yml is updated to stamp a version into the build (see
  // main.go's appVersion doc comment). Still wired in now so the frontend
  // half doesn't have to be revisited once that's fixed.
  const updateButton = document.createElement("button");
  updateButton.type = "button";
  updateButton.className = "secondary desktop-only"; // the web server is updated by installing a release
  updateButton.textContent = "Check for Updates";
  updateButton.onclick = () => {
    void (async () => {
      updateButton.disabled = true;
      const previousLabel = updateButton.textContent;
      try {
        const result = await checkForUpdate();
        if (!result.available) {
          updateButton.textContent = "Up to date";
          setTimeout(() => (updateButton.textContent = previousLabel), 2000);
          return;
        }
        if (confirm(`Version ${result.version} is available. Download and install it now?`)) {
          updateButton.textContent = "Updating…";
          await applyUpdate();
        }
      } catch (err) {
        alert(`Update check failed: ${err}`);
        updateButton.textContent = previousLabel;
      } finally {
        updateButton.disabled = false;
      }
    })();
  };

  // Which build this is, beside the update check so "am I on the latest?" is
  // answerable at a glance. A local build (never stamped by the release
  // workflow) reports "0.0.0-dev"; shown as "dev build" rather than a version
  // that looks real.
  const versionLabel = document.createElement("span");
  versionLabel.className = "app-version";
  versionLabel.title = "Installed version";
  void getVersion()
    .then((version) => {
      versionLabel.textContent = version.endsWith("-dev") ? "dev build" : version.startsWith("v") ? version : `v${version}`;
    })
    .catch(() => {
      // Purely informational; an unreadable version just leaves the label blank.
    });
  return { versionLabel, updateButton };
}
