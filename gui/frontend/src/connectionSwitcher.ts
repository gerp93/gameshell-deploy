import {
  IS_WEB,
  addServer,
  getConnection,
  onManageServers,
  removeServer,
  selectScope,
  setLocalFallback,
  updateServer,
  type ConnectionInfo,
  type SavedServer,
} from "./api";
import { FALLBACK_LABEL, FALLBACK_NOTE } from "./localFallback";
import { icon } from "./icons";

// The scope switcher in the header: [ This computer | Server A | Server B ].
//
// The app works fully on its own: with no deploy server saved, "This computer" is
// the only scope. Once a deploy server is saved the server is the main place to
// deploy and "This computer" is only a fallback: it is left out of the bar (and
// the app opens on the last-used server) unless "Also allow deploying from this
// computer (fallback)" is ticked in the Deploy servers dialog, or this run was
// started with --local. Go decides that (ConnectionInfo.localAllowed); this file
// only draws it. Each saved server is a scope:
// choosing it makes the window show that server's own gameshell-deploy web UI
// (for example one on a home server over Tailscale). Nothing is saved or
// contacted until the user adds a server or picks one; the choice is remembered
// across launches. The bar is the same in every scope and in the same place: on
// a server the rest of the window is that server's own web UI in a frame under
// this header (see remoteApp.ts), so the bar is always this app's own. The native
// Deploy server menu and Ctrl+Shift+L are extras.
//
// A few servers show as segments; many servers, or a narrow window, show the
// same choices as a drop-down (see the .scope-* rules in style.css).
//
// Desktop shell only. In a browser the page already is a server's.

const MANAGE_HASH = "#manage-servers";
const SEGMENTS_MAX = 3; // more saved servers than this are shown as a drop-down

const ADD_VALUE = "\u0000add";
const MANAGE_VALUE = "\u0000manage";

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

export function createConnectionSwitcher(): HTMLElement {
  const wrap = el("span", "scope-switcher desktop-only");
  if (IS_WEB) return wrap;

  let info: ConnectionInfo = {
    scope: "local",
    servers: [],
    localAllowed: true,
    allowLocalFallback: false,
    suggested: { id: "", name: "", url: "" },
  };

  const group = el("div", "scope-seg");
  group.setAttribute("role", "group");
  group.setAttribute("aria-label", "Where gameshell-deploy runs");
  const select = el("select", "scope-select");
  select.setAttribute("aria-label", "Where gameshell-deploy runs");
  const gear = el("button", "icon-button scope-gear");
  gear.append(icon("settings"));
  gear.type = "button";
  gear.title = "Manage deploy servers…";
  gear.setAttribute("aria-label", "Manage deploy servers");

  const manageDialog = el("dialog", "connection-dialog");
  const editDialog = el("dialog", "connection-dialog");
  // Says what the bar chooses: where deploys run (not where a game runs).
  const caption = el("span", "scope-caption", "Deploy from");
  wrap.append(caption, group, select, gear, manageDialog, editDialog);

  // --- switching ---------------------------------------------------------

  const switchTo = (scope: string): void => {
    if (scope === info.scope) return;
    void selectScope(scope)
      .then(() => {
        // The start page decides what to show for the saved scope: the page
        // that checks the server and goes there.
        window.location.assign("/");
      })
      .catch((err) => window.alert(String(err?.message ?? err)));
  };

  const render = (): void => {
    wrap.classList.toggle("many", info.servers.length > SEGMENTS_MAX);

    group.replaceChildren();
    const segment = (label: string, active: boolean, onclick: () => void, extra = "", glyph?: "monitor" | "server", note = ""): void => {
      const b = el("button", `scope-segment${active ? " active" : ""}${extra}`);
      if (glyph) b.append(icon(glyph));
      b.append(el("span", "scope-name", label));
      if (note) b.append(el("span", "scope-note", note));
      b.type = "button";
      b.setAttribute("aria-pressed", String(active));
      b.title = note ? `${label} (${note})` : label;
      b.onclick = onclick;
      group.appendChild(b);
    };
    // With a deploy server saved, this computer is only the fallback: say so on
    // the segment itself.
    const fallback = info.servers.length > 0;
    if (info.localAllowed) segment("This computer", info.scope === "local", () => switchTo("local"), fallback ? " fallback" : "", "monitor", fallback ? "fallback" : "");
    for (const sv of info.servers) segment(sv.name, info.scope === sv.id, () => switchTo(sv.id), "", "server");
    if (info.servers.length === 0) segment("Add deploy server…", false, () => openEdit(null), " add");

    select.replaceChildren();
    const option = (value: string, label: string): void => {
      const o = el("option", undefined, label);
      o.value = value;
      select.appendChild(o);
    };
    if (info.localAllowed) option("local", info.servers.length > 0 ? "This computer (fallback)" : "This computer");
    for (const sv of info.servers) option(sv.id, sv.name);
    option(ADD_VALUE, "Add deploy server…");
    if (info.servers.length > 0) option(MANAGE_VALUE, "Manage deploy servers…");
    select.value = info.scope;

    gear.hidden = info.servers.length === 0;
    if (manageDialog.open) renderManage();
  };

  select.onchange = () => {
    const v = select.value;
    select.value = info.scope; // the dialogs below do not change the scope by themselves
    if (v === ADD_VALUE) openEdit(null);
    else if (v === MANAGE_VALUE) openManage();
    else switchTo(v);
  };
  gear.onclick = () => openManage();

  // --- manage servers ------------------------------------------------------

  function renderManage(): void {
    manageDialog.replaceChildren();
    const form = el("form");
    form.method = "dialog";
    form.appendChild(el("h2", undefined, "Deploy servers"));
    form.appendChild(
      el(
        "p",
        undefined,
        "gameshell-deploy works on its own, on this computer, until you save a deploy server. A deploy server is a machine that " +
          "runs gameshell-deploy's web UI and the deploy scripts for you (for example a home server reached over Tailscale). It " +
          "is not necessarily where your games run. Save one here and switch to it from the header. Nothing is contacted until " +
          "you pick a deploy server.",
      ),
    );

    if (info.servers.length > 0) {
      form.appendChild(
        el(
          "p",
          undefined,
          "While a deploy server is saved, it is the main place to deploy and this app opens on it (the last one you used). " +
            "This computer is hidden unless you allow it below. Removing the last deploy server brings this computer back on its own.",
        ),
      );
    }

    const list = el("ul", "server-list");
    if (info.servers.length === 0) list.appendChild(el("li", "dim", "No deploy servers saved."));
    for (const sv of info.servers) {
      const li = el("li");
      const text = el("span", "server-text");
      const nameEl = el("strong", "server-name", sv.name);
      nameEl.title = sv.name;
      const urlEl = el("span", "server-url", sv.url);
      urlEl.title = sv.url;
      text.append(nameEl, urlEl);
      const actions = el("span", "server-actions");
      const edit = el("button", "secondary", "Edit deploy server…");
      edit.type = "button";
      edit.onclick = () => openEdit(sv);
      const remove = el("button", "secondary", "Remove deploy server");
      remove.type = "button";
      let armed: number | undefined;
      remove.onclick = () => {
        if (armed === undefined) {
          // A second click confirms; it disarms itself if left alone.
          remove.textContent = "Really remove?";
          armed = window.setTimeout(() => {
            armed = undefined;
            remove.textContent = "Remove deploy server";
          }, 4000);
          return;
        }
        window.clearTimeout(armed);
        void removeServer(sv.id)
          .then((next) => {
            const was = info.scope;
            info = next;
            // Removing the shown server moves the window to another scope.
            if (next.scope !== was) window.location.assign("/");
            else render();
          })
          .catch((err) => window.alert(String(err?.message ?? err)));
      };
      actions.append(edit, remove);
      li.append(text, actions);
      list.appendChild(li);
    }
    form.appendChild(list);

    if (info.servers.length > 0) {
      const box = el("div", "fallback-box");
      const label = el("label", "fallback-check");
      const check = el("input");
      check.type = "checkbox";
      check.checked = info.allowLocalFallback;
      label.append(check, document.createTextNode(` ${FALLBACK_LABEL}`));
      const note = el("p", "dim", FALLBACK_NOTE);
      const status = el("p", "connection-error");
      status.setAttribute("role", "alert");
      check.onchange = () => {
        status.textContent = "";
        check.disabled = true;
        const was = info.scope;
        void setLocalFallback(check.checked)
          .then((next) => {
            info = next;
            // Turning it off while on this computer moves the window to a server.
            if (next.scope !== was) window.location.assign("/");
            else render();
          })
          .catch((err) => {
            check.checked = info.allowLocalFallback;
            check.disabled = false;
            status.textContent = String(err?.message ?? err);
          });
      };
      box.append(label, note, status);
      form.appendChild(box);
    }

    const actions = el("div", "connection-actions");
    const add = el("button", "secondary", "Add deploy server…");
    add.type = "button";
    add.onclick = () => openEdit(null);
    const close = el("button", undefined, "Close");
    close.type = "button";
    close.onclick = () => manageDialog.close();
    actions.append(add, el("span", "spacer"), close);
    form.appendChild(actions);
    manageDialog.appendChild(form);
  }

  function openManage(): void {
    renderManage();
    if (!manageDialog.open) manageDialog.showModal();
  }

  // --- add / edit a server ---------------------------------------------------

  function openEdit(existing: SavedServer | null): void {
    editDialog.replaceChildren();
    const form = el("form");
    form.method = "dialog";
    form.appendChild(el("h2", undefined, existing ? "Edit deploy server" : "Add a deploy server (optional)"));
    if (!existing) {
      form.appendChild(
        el(
          "p",
          undefined,
          "A deploy server is a machine that runs gameshell-deploy's web UI and the deploy scripts for you (for example a home " +
            "server reached over Tailscale). It is not necessarily where your games run. Only the page itself is loaded here; " +
            "nothing is stored or sent, and the deploy server checks who you are on its own. Nothing is saved until you add it. " +
            "Once one is saved, it becomes the main place to deploy and this computer is hidden unless you allow it as a fallback.",
        ),
      );
    }

    const nameLabel = el("label", undefined, "Name");
    const name = el("input");
    name.type = "text";
    name.spellcheck = false;
    name.autocomplete = "off";
    name.maxLength = 40;
    name.placeholder = "Defaults to the address’s host name";
    nameLabel.appendChild(name);
    const addrLabel = el("label", undefined, "Web UI address");
    const addr = el("input");
    addr.type = "text";
    addr.spellcheck = false;
    addr.autocomplete = "off";
    addr.placeholder = "https://your-server.example.ts.net:8101";
    addrLabel.appendChild(addr);
    const error = el("p", "connection-error");
    error.setAttribute("role", "alert");

    // The first server gets the maintainer's own as a suggestion, which is only
    // text in the field: clear or replace it. A later one starts empty.
    if (existing) {
      name.value = existing.name;
      addr.value = existing.url;
    } else if (info.servers.length === 0) {
      name.value = info.suggested.name;
      addr.value = info.suggested.url;
    }

    const clear = el("button", "secondary", "Clear");
    clear.type = "button";
    const cancel = el("button", "secondary", "Cancel");
    cancel.type = "button";
    const confirm = el("button", undefined, existing ? "Save" : "Add and connect");
    confirm.type = "button";

    const refresh = (): void => {
      confirm.disabled = addr.value.trim() === "";
    };
    name.oninput = refresh;
    addr.oninput = refresh;
    clear.onclick = () => {
      name.value = "";
      addr.value = "";
      error.textContent = "";
      refresh();
      name.focus();
    };
    cancel.onclick = () => editDialog.close();
    confirm.onclick = () => {
      error.textContent = "";
      confirm.disabled = true;
      const n = name.value.trim();
      const a = addr.value.trim();
      const request = existing ? updateServer(existing.id, n, a) : addServer(n, a);
      void request
        .then((next) => {
          info = next;
          if (!existing) {
            // Added and now the active scope: the start page checks the server
            // and goes there.
            window.location.assign("/");
            return;
          }
          editDialog.close();
          render();
        })
        .catch((err) => {
          error.textContent = String(err?.message ?? err);
          refresh();
        });
    };
    const submitOnEnter = (e: KeyboardEvent): void => {
      if (e.key === "Enter") {
        e.preventDefault();
        if (!confirm.disabled) confirm.click();
      }
    };
    name.onkeydown = submitOnEnter;
    addr.onkeydown = submitOnEnter;

    const actions = el("div", "connection-actions");
    actions.append(clear, el("span", "spacer"), cancel, confirm);
    form.append(nameLabel, addrLabel, error, actions);
    editDialog.appendChild(form);
    refresh();
    if (!editDialog.open) editDialog.showModal();
    (existing ? name : addr.value ? confirm : addr).focus();
  }

  // --- start-up ----------------------------------------------------------------

  // The native menu's "Manage deploy servers…" (an event) and the address
  // #manage-servers open the list; the address is then dropped so a reload does
  // not open it again.
  const handleHash = (): void => {
    if (window.location.hash !== MANAGE_HASH) return;
    history.replaceState(null, "", window.location.pathname + window.location.search);
    openManage();
  };
  window.addEventListener("hashchange", handleHash);
  onManageServers(openManage);

  render();
  void getConnection()
    .then((next) => {
      info = next;
      render();
      handleHash();
    })
    .catch(() => {
      // Without the list the header still offers This computer, which is all
      // this page can be showing anyway.
    });

  return wrap;
}
