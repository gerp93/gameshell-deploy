import { icon, type IconName } from "./icons";

// Small DOM helpers shared by the panels, so every screen is built from the
// same few pieces (a section card, a field label, a tag) and looks the same.

export function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

export function button(text: string, opts: { variant?: "primary" | "secondary" | "danger" | "ghost"; icon?: IconName; title?: string } = {}): HTMLButtonElement {
  const b = el("button", opts.variant && opts.variant !== "primary" ? opts.variant : undefined);
  b.type = "button";
  if (opts.icon) b.append(icon(opts.icon));
  if (text) b.append(document.createTextNode(text));
  if (opts.title) b.title = opts.title;
  return b;
}

// A square button with only an icon; aria-label carries the name.
export function iconButton(name: IconName, label: string, className = "icon-button"): HTMLButtonElement {
  const b = el("button", className);
  b.type = "button";
  b.title = label;
  b.setAttribute("aria-label", label);
  b.append(icon(name));
  return b;
}

export interface Section {
  el: HTMLElement;
  head: HTMLElement;
  title: HTMLElement;
  actions: HTMLElement;
  desc: HTMLElement;
  body: HTMLElement;
}

// A titled card. desc is a one-line explanation under the title (hidden when
// empty); actions sit at the right of the title row.
export function section(titleText: string, description = "", className = ""): Section {
  const root = el("section", `section${className ? " " + className : ""}`);
  const head = el("div", "section-head");
  const titles = el("div", "section-titles");
  const title = el("h3", "section-title", titleText);
  const desc = el("p", "section-desc", description);
  titles.append(title, desc);
  const actions = el("div", "section-actions");
  head.append(titles, actions);
  const body = el("div", "section-body");
  root.append(head, body);
  return { el: root, head, title, actions, desc, body };
}

// A field label: the human name, and (when given) the deploy.conf / env name
// beside it in monospace, so the screen reads plainly but the exact key is
// still there to search for.
export function fieldLabel(title: string, key = "", htmlFor = ""): HTMLLabelElement {
  const label = el("label", "field-label");
  if (htmlFor) label.htmlFor = htmlFor;
  label.append(el("span", "field-title", title));
  if (key) label.append(el("code", "field-key", key));
  return label;
}

// Splits "GPG_PASSPHRASE (only if restoring a backup)" into the env-style name
// and the note after it, for labels that are named after a variable.
export function keyLabel(text: string): HTMLLabelElement {
  const label = el("label", "field-label");
  const m = /^([A-Z][A-Z0-9_]*)(?:\s+(.*))?$/.exec(text);
  if (m) {
    label.append(el("code", "field-key strong", m[1]));
    if (m[2]) label.append(el("span", "field-note", m[2].replace(/^\((.*)\)$/, "$1")));
  } else {
    label.append(el("span", "field-title", text));
  }
  return label;
}

let nextId = 0;
export function uid(prefix: string): string {
  return `${prefix}-${++nextId}`;
}

export type TagKind = "neutral" | "accent" | "ok" | "fail" | "override";

export function tag(text: string, kind: TagKind = "neutral"): HTMLElement {
  return el("span", `tag tag-${kind}`, text);
}

// A labelled toggle (a checkbox drawn as a switch).
export function toggle(text: string, className = ""): { el: HTMLLabelElement; input: HTMLInputElement; text: Text } {
  const label = el("label", `switch${className ? " " + className : ""}`);
  const input = el("input");
  input.type = "checkbox";
  input.setAttribute("role", "switch");
  const track = el("span", "switch-track");
  const t = document.createTextNode(text);
  const textSpan = el("span", "switch-text");
  textSpan.append(t);
  label.append(input, track, textSpan);
  return { el: label, input, text: t };
}

// A radio choice drawn as a selectable row/card.
export function choice(name: string, value: string, title: string, detail = ""): { el: HTMLLabelElement; input: HTMLInputElement } {
  const label = el("label", "choice");
  const input = el("input");
  input.type = "radio";
  input.name = name;
  input.value = value;
  const text = el("span", "choice-text");
  text.append(el("span", "choice-title", title));
  if (detail) text.append(el("span", "choice-detail", detail));
  label.append(input, text);
  return { el: label, input };
}

// The sticky bar at the bottom of a form: a status message on the left, the
// form's buttons on the right. Stays on screen while the form scrolls.
export function actionBar(): { el: HTMLElement; status: HTMLElement; buttons: HTMLElement } {
  const bar = el("div", "action-bar");
  const status = el("div", "action-status");
  status.setAttribute("aria-live", "polite");
  const buttons = el("div", "action-buttons");
  bar.append(status, buttons);
  return { el: bar, status, buttons };
}

// A field row's "where this value comes from" marker for a value that can be
// overridden for one run: "Saved" when it matches deploy.conf, otherwise
// "This deploy only" plus a reset link back to the saved value.
export function createOverrideMarker(onReset: () => void): { el: HTMLElement; set: (overridden: boolean, savedText: string, persists?: boolean) => void } {
  const wrap = el("span", "override-marker");
  const badge = el("span", "tag");
  const reset = el("button", "link-button");
  reset.type = "button";
  reset.append(icon("undo"));
  const resetText = document.createTextNode("");
  reset.append(resetText);
  reset.onclick = onReset;
  wrap.append(badge, reset);
  return {
    el: wrap,
    // persists: the override is written to deploy.conf once the run succeeds
    // (the deploy destination), rather than being for this run only.
    set(overridden, savedText, persists = false) {
      badge.className = overridden ? "tag tag-override" : "tag tag-neutral";
      badge.textContent = overridden ? (persists ? "Changing from deploy.conf" : "Override · this deploy only") : "From deploy.conf";
      badge.title = overridden
        ? persists
          ? `deploy.conf says ${savedText}; it is updated to the new value once the deploy succeeds.`
          : `deploy.conf says ${savedText}; this deploy uses something else and nothing is saved.`
        : `The value saved in deploy.conf (${savedText}).`;
      reset.hidden = !overridden;
      resetText.textContent = ` Use saved (${savedText})`;
    },
  };
}

export function matchesNarrow(): boolean {
  return window.matchMedia("(max-width: 760px)").matches;
}

// A "⋯" button with a small drop-down of actions. Closes on a pick, on a click
// elsewhere, and on Escape.
export function createMenu(label: string, items: Array<{ text: string; icon?: IconName; danger?: boolean; onclick: () => void }>): {
  el: HTMLElement;
  trigger: HTMLButtonElement;
  setDisabled: (disabled: boolean, title?: string) => void;
} {
  const wrap = el("div", "menu-wrap");
  const trigger = iconButton("more", label);
  trigger.setAttribute("aria-haspopup", "menu");
  trigger.setAttribute("aria-expanded", "false");
  const menu = el("div", "menu");
  menu.setAttribute("role", "menu");
  menu.hidden = true;
  const buttons: HTMLButtonElement[] = [];
  const close = () => {
    menu.hidden = true;
    trigger.setAttribute("aria-expanded", "false");
    document.removeEventListener("click", outside, true);
    document.removeEventListener("keydown", onKey, true);
  };
  const outside = (e: MouseEvent) => {
    if (!wrap.contains(e.target as Node)) close();
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      close();
      trigger.focus();
    }
  };
  for (const item of items) {
    const b = el("button", `menu-item${item.danger ? " danger" : ""}`);
    b.type = "button";
    b.setAttribute("role", "menuitem");
    if (item.icon) b.append(icon(item.icon));
    b.append(document.createTextNode(item.text));
    b.onclick = () => {
      close();
      item.onclick();
    };
    buttons.push(b);
    menu.append(b);
  }
  trigger.onclick = () => {
    if (!menu.hidden) return close();
    menu.hidden = false;
    trigger.setAttribute("aria-expanded", "true");
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", onKey, true);
    buttons.find((b) => !b.disabled)?.focus();
  };
  wrap.append(trigger, menu);
  return {
    el: wrap,
    trigger,
    setDisabled(disabled, title = "") {
      for (const b of buttons) {
        b.disabled = disabled;
        b.title = title;
      }
    },
  };
}
