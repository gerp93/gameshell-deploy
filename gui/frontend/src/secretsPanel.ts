// The web UI's "Reload secrets" row: says where the server's secrets are kept
// and restarts the server so a value changed there is picked up (they are read
// once, at startup). Web only, and only when the server can reload; elsewhere
// the element stays hidden, so the desktop app is unchanged.

import { IS_WEB, getSecretsInfo, reloadSecrets } from "./api";
import { button as makeButton, el as make, section } from "./ui";

export function createSecretsPanel(): { el: HTMLElement } {
  const card = section("Server secrets", "", "secrets-panel");
  const el = card.el;
  el.hidden = true;

  const text = card.desc;
  const source = make("p", "secrets-source");
  const button = makeButton("Reload secrets", { variant: "secondary", icon: "refresh" });
  const status = make("span", "secret-check-result");
  card.actions.append(button);
  card.body.append(source, status);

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
        text.textContent = "Read once when the server starts. After you change one in the store, reload them here.";
        source.textContent = info.source;
        el.hidden = false;
      })
      .catch(() => {});
  }
  return { el };
}
