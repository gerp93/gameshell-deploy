// The web UI's DigitalOcean reaper panel: the mode, when it last ran and runs
// next, what the last pass found or deleted, and the newest log entries, with a
// button that runs a pass now (in the configured mode — in report mode it only
// lists). Web only: the desktop app has no reaper, so the element stays hidden
// there and nothing is ever requested from the backend.

import { IS_WEB, getReaperStatus, runReaperNow, type ReaperEntry, type ReaperStatus } from "./api";

const REFRESH_MS = 30_000;

function when(iso: string): string {
  if (!iso) return "never";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
}

function modeText(s: ReaperStatus): string {
  switch (s.mode) {
    case "delete":
      return "DELETING";
    case "off":
      return "off";
    default:
      return "report only";
  }
}

function entryTable(entries: ReaperEntry[], empty: string): HTMLElement {
  if (entries.length === 0) {
    const p = document.createElement("p");
    p.className = "hint";
    p.textContent = empty;
    return p;
  }
  const table = document.createElement("table");
  table.className = "reaper-table";
  const head = table.createTHead().insertRow();
  for (const h of ["Time", "Outcome", "Type", "Name", "ID", "Age", "Region", "Note"]) {
    const th = document.createElement("th");
    th.textContent = h;
    head.append(th);
  }
  const body = table.createTBody();
  for (const e of entries) {
    const tr = body.insertRow();
    const cells = [when(e.time), e.outcome, e.type, e.name, e.id, e.age, e.region, e.error ?? ""];
    cells.forEach((text, i) => {
      const td = tr.insertCell();
      td.textContent = text;
      if (i === 1) td.className = `reaper-outcome ${e.outcome.replace(/[^a-z]/g, "-")}`;
    });
  }
  return table;
}

export function createReaperPanel(): { el: HTMLElement } {
  const el = document.createElement("details");
  el.className = "reaper-panel";
  el.hidden = true;

  const summary = document.createElement("summary");
  const body = document.createElement("div");
  el.append(summary, body);

  let timer: number | undefined;
  let busy = false;

  function paint(s: ReaperStatus) {
    el.hidden = !s.enabled;
    if (!s.enabled) return;
    summary.textContent = `DigitalOcean reaper — ${modeText(s)}`;
    summary.className = s.mode === "delete" ? "reaper-delete" : "";
    body.replaceChildren();

    const warn = document.createElement("p");
    warn.className = "hint reaper-warning";
    warn.textContent =
      `Droplets older than ${s.maxAge} are ${s.mode === "delete" ? "DELETED" : "listed (nothing is deleted)"}, ` +
      "along with the volumes and reserved IPs attached to them. A game's database lives on its droplet, so this destroys it unless a backup was taken — the reaper takes none.";
    body.append(warn);

    const facts = document.createElement("p");
    facts.className = "hint";
    facts.textContent =
      `Mode: ${modeText(s)} · every ${s.interval} · last run: ${when(s.lastRun)} · next run: ${s.mode === "off" ? "—" : when(s.nextRun)}` +
      (s.running ? " · running now" : "");
    body.append(facts);

    for (const w of s.warnings ?? []) {
      const p = document.createElement("p");
      p.className = "secret-check-result fail";
      p.textContent = w;
      body.append(p);
    }
    if (!s.tokenPresent && s.mode !== "off") {
      const p = document.createElement("p");
      p.className = "secret-check-result fail";
      p.textContent = "DIGITALOCEAN_ACCESS_TOKEN is not set on the server, so passes are skipped.";
      body.append(p);
    }

    const row = document.createElement("div");
    row.className = "row";
    const button = document.createElement("button");
    button.type = "button";
    button.className = "secondary";
    button.textContent = s.mode === "delete" ? "Run a pass now (deletes)" : "Run a pass now (report)";
    button.disabled = s.mode === "off" || busy;
    const result = document.createElement("span");
    result.className = "secret-check-result";
    button.onclick = async () => {
      if (s.mode === "delete" && !window.confirm(`Run a pass now? Every droplet older than ${s.maxAge} will be deleted.`)) return;
      busy = true;
      button.disabled = true;
      result.className = "secret-check-result";
      result.textContent = "Running…";
      try {
        paint(await runReaperNow());
      } catch (err) {
        result.className = "secret-check-result fail";
        result.textContent = err instanceof Error ? err.message : String(err);
        button.disabled = false;
      } finally {
        busy = false;
      }
    };
    row.append(button, result);
    body.append(row);

    const h1 = document.createElement("h4");
    h1.textContent = "Last pass";
    body.append(h1);
    if (s.lastPass) {
      const p = document.createElement("p");
      p.className = "hint";
      p.textContent = `${when(s.lastPass.time)} (${s.lastPass.mode}): ${s.lastPass.summary}`;
      body.append(p, entryTable(s.lastPass.entries ?? [], "Nothing to list."));
    } else {
      const p = document.createElement("p");
      p.className = "hint";
      p.textContent = "No pass has run since the server started.";
      body.append(p);
    }

    const h2 = document.createElement("h4");
    h2.textContent = "Recent log";
    body.append(h2, entryTable(s.recent ?? [], "The log is empty."));
  }

  async function refresh() {
    if (busy) return;
    try {
      paint(await getReaperStatus());
    } catch {
      // Leave the panel as it was; the next refresh tries again.
    }
  }

  if (IS_WEB) {
    void refresh();
    timer = window.setInterval(() => void refresh(), REFRESH_MS);
    window.addEventListener("beforeunload", () => window.clearInterval(timer));
  }
  return { el };
}
