import { IS_FRAMED, IS_WEB } from "./api";
import { icon, type IconName } from "./icons";
import { preflightSummary } from "./preflightPanel";
import { el, iconButton } from "./ui";

// Settings: everything about the tool rather than about one game — the
// prerequisite checks, in the web UI the server's secrets and the DigitalOcean
// reaper, and the app's own settings (theme, version, updates, data folder).
//
// Two parts. The sheet (a side drawer on a wide window, a full-height sheet on
// a phone) shows one page at a time under a row of tabs. The nav is a labelled
// list at the foot of the games list, one row per page with its state ("All
// pass", "Report only"), so each is findable where the games are rather than
// behind one status chip. The header's gear opens the sheet too.

export type SystemPage = "checks" | "secrets" | "reaper" | "app";

export interface SystemSheetParts {
  preflight: { el: HTMLElement; recheck: HTMLButtonElement };
  // Web only; each hides itself (el.hidden) where it doesn't apply, and its page
  // and nav row follow.
  secrets: HTMLElement;
  reaper: HTMLElement;
  // The app's own controls (theme, version, update, data folder).
  app: HTMLElement[];
}

export interface SystemSheet {
  el: HTMLDialogElement;
  open: (page?: SystemPage) => void;
  // The rows for the sidebar.
  nav: HTMLElement;
  // Re-reads every page's state (call when the checks change).
  render: () => void;
}

// title: the sidebar row; tab: the sheet's tab, short enough for four on a phone.
const LABELS: Record<SystemPage, { title: string; tab: string; icon: IconName }> = {
  checks: { title: "Prerequisites", tab: "Checks", icon: "check" },
  secrets: { title: "Server secrets", tab: "Secrets", icon: "eye" },
  reaper: { title: "Cleanup reaper", tab: "Reaper", icon: "trash" },
  app: { title: "App", tab: "App", icon: "settings" },
};
const ORDER: SystemPage[] = ["checks", "secrets", "reaper", "app"];

export function createSystemSheet(parts: SystemSheetParts): SystemSheet {
  const dialog = el("dialog", "sheet");
  dialog.setAttribute("aria-label", "Settings");

  const head = el("div", "sheet-head");
  const title = el("h2", undefined, "Settings");
  const close = iconButton("close", "Close");
  close.onclick = () => dialog.close();
  head.append(title, close);

  // --- pages --------------------------------------------------------------

  const checksPage = el("div", "sheet-page");
  const checksHead = el("div", "sheet-page-head");
  checksHead.append(
    el("p", "hint", "Tools the deploy scripts need, and whether each game's repositories can be reached."),
    parts.preflight.recheck,
  );
  checksPage.append(checksHead, parts.preflight.el);

  const appPage = el("div", "sheet-page app-settings");
  for (const node of parts.app) appPage.append(node);

  const pages: Record<SystemPage, HTMLElement> = {
    checks: checksPage,
    secrets: wrap(parts.secrets),
    reaper: wrap(parts.reaper),
    app: appPage,
  };
  // The reaper is a collapsible section elsewhere; on its own page it is always open.
  if (parts.reaper instanceof HTMLDetailsElement) {
    const reaper = parts.reaper;
    reaper.open = true;
    reaper.classList.add("pinned-open");
    reaper.addEventListener("toggle", () => {
      if (!reaper.open) reaper.open = true;
    });
  }

  function available(page: SystemPage): boolean {
    if (page === "secrets") return IS_WEB && !parts.secrets.hidden;
    if (page === "reaper") return IS_WEB && !parts.reaper.hidden;
    if (page === "app") {
      // Inside the desktop app's window the theme, version and updates belong
      // to the window's own header, so the page has only what that header lacks.
      return !(IS_FRAMED && parts.app.every((n) => n.classList.contains("shell-owned") || n.classList.contains("desktop-only")));
    }
    return true;
  }

  // --- tabs ---------------------------------------------------------------

  const tabRow = el("div", "segmented sheet-tabs");
  tabRow.setAttribute("role", "tablist");
  const tabs = {} as Record<SystemPage, HTMLButtonElement>;
  for (const page of ORDER) {
    const tab = el("button", "segment");
    tab.type = "button";
    tab.setAttribute("role", "tab");
    tab.textContent = LABELS[page].tab;
    tab.onclick = () => show(page);
    tabs[page] = tab;
    tabRow.append(tab);
  }

  const body = el("div", "sheet-body");
  body.append(...ORDER.map((p) => pages[p]));
  dialog.append(head, tabRow, body);

  let current: SystemPage = "checks";
  function show(page: SystemPage) {
    if (!available(page)) page = "checks";
    current = page;
    for (const p of ORDER) {
      const on = p === page;
      pages[p].hidden = !on;
      tabs[p].classList.toggle("active", on);
      tabs[p].setAttribute("aria-selected", String(on));
      tabs[p].hidden = !available(p);
    }
    // One tab left (the desktop app with nothing but checks): no tab row.
    tabRow.hidden = ORDER.filter(available).length < 2;
    body.scrollTop = 0;
  }

  // A click on the backdrop (outside the panel) closes it, as on a phone sheet.
  dialog.addEventListener("click", (e) => {
    if (e.target === dialog) dialog.close();
  });

  // --- sidebar nav ----------------------------------------------------------

  const nav = el("nav", "settings-nav");
  nav.setAttribute("aria-label", "Settings");
  nav.append(el("h2", "sidebar-heading", "Settings"));
  const rows = {} as Record<SystemPage, { row: HTMLButtonElement; dot: HTMLElement; detail: HTMLElement }>;
  for (const page of ORDER) {
    const row = el("button", "settings-nav-row");
    row.type = "button";
    row.dataset.page = page;
    const dot = el("span", "settings-nav-icon");
    dot.append(icon(LABELS[page].icon));
    const text = el("span", "settings-nav-text");
    const detail = el("span", "settings-nav-detail");
    text.append(el("span", "settings-nav-title", LABELS[page].title), detail);
    row.append(dot, text, icon("chevron", "icon chevron"));
    row.onclick = () => open(page);
    rows[page] = { row, dot, detail };
    nav.append(row);
  }

  function render() {
    const s = preflightSummary();
    const checks = rows.checks;
    checks.detail.textContent =
      s.status === "checking" ? "Checking…" : s.status === "ok" ? "All checks pass" : `${s.issues} issue${s.issues === 1 ? "" : "s"}`;
    checks.row.classList.toggle("fail", s.status === "fail");
    checks.row.classList.toggle("ok", s.status === "ok");
    checks.dot.replaceChildren(icon(s.status === "fail" ? "alert" : "check"));

    rows.secrets.detail.textContent = "Where they come from · reload";
    rows.reaper.detail.textContent = parts.reaper.querySelector(".section-head .tag")?.textContent ?? "";
    rows.reaper.row.classList.toggle("fail", Boolean(parts.reaper.querySelector(".reaper-delete")));
    rows.app.detail.textContent = IS_FRAMED ? "Data folder" : "Theme, version, updates";

    for (const page of ORDER) rows[page].row.hidden = !available(page);
    if (dialog.open) show(current);
  }

  // The secrets and reaper panels learn whether they apply (and the reaper its
  // mode) after a request; follow them.
  const observer = new MutationObserver(render);
  for (const part of [parts.secrets, parts.reaper]) {
    observer.observe(part, { attributes: true, attributeFilter: ["hidden"], childList: true, subtree: true });
  }

  function open(page: SystemPage = current) {
    show(page);
    if (!dialog.open) dialog.showModal();
  }

  render();
  return { el: dialog, open, nav, render };
}

function wrap(part: HTMLElement): HTMLElement {
  const page = el("div", "sheet-page");
  page.append(part);
  return page;
}

// One label/control row in the App page.
export function settingRow(label: string, control: HTMLElement, className = ""): HTMLElement {
  const row = el("div", `setting-row${className ? " " + className : ""}`);
  row.append(el("span", "setting-label", label), control);
  return row;
}
