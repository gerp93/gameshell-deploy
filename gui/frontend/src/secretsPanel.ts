// The web UI's "Reload secrets" row: says where the server's secrets are kept
// and restarts the server so a value changed there is picked up (they are read
// once, at startup). Web only, and only when the server can reload; elsewhere
// the element stays hidden, so the desktop app is unchanged.

import { IS_WEB, getSecretsInfo, reloadSecrets } from "./api";

export function createSecretsPanel(): { el: HTMLElement } {
  const el = document.createElement("section");
  el.className = "secrets-panel";
  el.hidden = true;

  const text = document.createElement("p");
  text.className = "hint";
  const row = document.createElement("div");
  row.className = "row";
  const button = document.createElement("button");
  button.type = "button";
  button.className = "secondary";
  button.textContent = "Reload secrets";
  const status = document.createElement("span");
  status.className = "secret-check-result";
  row.append(button, status);
  el.append(text, row);

  // After the server has been told to restart, wait for it to go away and come
  // back, then reload the page so every field reflects the new secrets.
  async function waitForRestart() {
    await new Promise((r) => setTimeout(r, 3000));
    for (let i = 0; i < 40; i++) {
      try {
        const res = await fetch("healthz", { cache: "no-store" });
        if (res.ok) {
          location.reload();
          return;
        }
      } catch {
        // Still down; keep waiting.
      }
      await new Promise((r) => setTimeout(r, 1500));
    }
    status.className = "secret-check-result fail";
    status.textContent = "The server has not come back yet. Reload this page in a moment.";
    button.disabled = false;
  }

  button.onclick = async () => {
    button.disabled = true;
    status.className = "secret-check-result";
    status.textContent = "Reloading…";
    try {
      await reloadSecrets();
    } catch (err) {
      status.className = "secret-check-result fail";
      status.textContent = err instanceof Error ? err.message : String(err);
      button.disabled = false;
      return;
    }
    status.textContent = "Restarting the server to read the secrets again — this page reconnects by itself.";
    void waitForRestart();
  };

  if (IS_WEB) {
    void getSecretsInfo()
      .then((info) => {
        if (!info.web || !info.canReload) return;
        text.textContent = `Secrets are read from ${info.source}. They are loaded when the server starts, so after you change one there, click Reload secrets.`;
        el.hidden = false;
      })
      .catch(() => {});
  }
  return { el };
}
