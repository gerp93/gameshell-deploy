import { IS_FRAMED } from "./api";
import { el, iconButton, section } from "./ui";

// The System sheet: everything about the tool rather than about one game, in
// one place instead of stacked above the game list — the prerequisite checks,
// and in the web UI the server's secrets and the DigitalOcean reaper, plus the
// app's own settings (theme, version, updates, data folder). A side drawer on a
// wide window, a full-height sheet on a phone. Opened from the health chip and
// the header's settings button.

export interface SystemSheetParts {
  preflight: { el: HTMLElement; recheck: HTMLButtonElement };
  // Web only; each hides itself where it doesn't apply.
  secrets: HTMLElement;
  reaper: HTMLElement;
  // The app's own controls (theme, version, update, data folder).
  app: HTMLElement[];
}

export function createSystemSheet(parts: SystemSheetParts): { el: HTMLDialogElement; open: () => void } {
  const dialog = el("dialog", "sheet");
  dialog.setAttribute("aria-label", "System");

  const head = el("div", "sheet-head");
  const title = el("h2", undefined, "System");
  const close = iconButton("close", "Close");
  close.onclick = () => dialog.close();
  head.append(title, close);

  const body = el("div", "sheet-body");

  const checks = section("Prerequisites", "Tools the deploy scripts need, and whether each game's repositories can be reached.");
  checks.actions.append(parts.preflight.recheck);
  checks.body.append(parts.preflight.el);

  const app = section("App");
  // Inside the desktop app's window the theme, version and updates belong to
  // the window's own header, so this page shows only what that header lacks.
  for (const node of parts.app) app.body.append(node);
  app.el.hidden = IS_FRAMED && parts.app.every((n) => n.classList.contains("shell-owned") || n.classList.contains("desktop-only"));

  body.append(checks.el, parts.secrets, parts.reaper, app.el);
  dialog.append(head, body);

  // A click on the backdrop (outside the panel) closes it, as on a phone sheet.
  dialog.addEventListener("click", (e) => {
    if (e.target === dialog) dialog.close();
  });

  return {
    el: dialog,
    open: () => {
      if (!dialog.open) dialog.showModal();
    },
  };
}

// One label/control row in the App section.
export function settingRow(label: string, control: HTMLElement, className = ""): HTMLElement {
  const row = el("div", `setting-row${className ? " " + className : ""}`);
  row.append(el("span", "setting-label", label), control);
  return row;
}
