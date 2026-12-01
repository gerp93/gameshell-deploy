import { IS_WEB, getConnection, setConnection } from "./api";

// An optional extra: instead of running here, this window can show the
// gameshell-deploy web UI that someone hosts on a server (for example on a
// home server over Tailscale). The app works fully on its own without it: this
// computer is the default, nothing is contacted until an address is confirmed
// here, and the choice is remembered. Once on the server's page, the Connection
// menu (title bar) leads back to this computer.
//
// Desktop shell only. In a browser the page already is the server's.
export function createConnectionSwitcher(): HTMLElement {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "secondary desktop-only";
  button.textContent = "Connect to a server…";
  button.title = "Optional: show a gameshell-deploy web UI that you host on a server, instead of running here.";
  if (IS_WEB) return button;

  const dialog = document.createElement("dialog");
  dialog.className = "connection-dialog";
  dialog.innerHTML = `
    <form method="dialog">
      <h2>Connect to a server (optional)</h2>
      <p>gameshell-deploy works on its own: it runs the deploy scripts on this computer, and nothing here needs a server.</p>
      <p>If you also run the gameshell-deploy <em>web</em> UI on a server of yours (for example a home server, reached over
      Tailscale), this window can show that instead. Only the page itself is loaded: nothing is stored or sent, and the server
      checks who you are on its own. To come back, use <strong>Connection &rarr; This computer</strong> in the menu bar.</p>
      <label>Web UI address
        <input type="text" id="connection-url" spellcheck="false" autocomplete="off" placeholder="https://your-server.example.ts.net:8101" />
      </label>
      <p class="connection-error" role="alert"></p>
      <div class="connection-actions">
        <button type="button" class="secondary" data-act="clear">Clear</button>
        <span class="spacer"></span>
        <button type="button" class="secondary" data-act="cancel">Cancel</button>
        <button type="button" data-act="connect">Connect</button>
      </div>
    </form>`;
  const input = dialog.querySelector<HTMLInputElement>("#connection-url")!;
  const error = dialog.querySelector<HTMLElement>(".connection-error")!;
  const connect = dialog.querySelector<HTMLButtonElement>('[data-act="connect"]')!;
  const clear = dialog.querySelector<HTMLButtonElement>('[data-act="clear"]')!;
  const cancel = dialog.querySelector<HTMLButtonElement>('[data-act="cancel"]')!;

  const refresh = (): void => {
    connect.disabled = input.value.trim() === "";
  };
  input.oninput = refresh;
  clear.onclick = () => {
    input.value = "";
    error.textContent = "";
    refresh();
    input.focus();
  };
  cancel.onclick = () => dialog.close();
  connect.onclick = () => {
    error.textContent = "";
    connect.disabled = true;
    void setConnection("holocron", input.value.trim())
      .then(() => {
        // The start page decides what to show for the saved mode: the page that
        // checks the server and goes there.
        window.location.assign("/");
      })
      .catch((err) => {
        error.textContent = String(err?.message ?? err);
        refresh();
      });
  };
  input.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      if (!connect.disabled) connect.click();
    }
  };

  button.onclick = () => {
    error.textContent = "";
    // Suggest the last address, else the one this app knows about; the person
    // can clear or replace it, and nothing is contacted until Connect.
    void getConnection()
      .then((info) => {
        input.value = info.holocronURL || "";
      })
      .catch(() => {
        input.value = "";
      })
      .finally(() => {
        refresh();
        dialog.showModal();
        input.focus();
        input.select();
      });
  };

  const wrap = document.createElement("span");
  wrap.append(button, dialog);
  return wrap;
}
