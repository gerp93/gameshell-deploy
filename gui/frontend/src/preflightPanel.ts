import { runPreflightChecks, type PreflightResult } from "./api";
import { state, notify } from "./state";
import { button, el } from "./ui";
import { icon } from "./icons";

// The prerequisite checks (doctl, gpg, ssh, WSL on Windows, and each game's
// repos). Most of the time every check passes and the detail is just noise, so
// the list lives in the System sheet; what is always on screen is the health
// chip (createHealthChip) and, only while something fails, a banner above the
// selected game (createPrereqBanner) that opens the list.

export interface PreflightSummary {
  status: "checking" | "ok" | "fail";
  // Failing checks, tool-wide and per game together.
  issues: number;
  // Failing tool-wide checks only: these are what block deploying any game.
  blocking: number;
}

// Failing per-game checks (see PreflightResult.games). Counted in the summary,
// but never part of state.ts's preflightPassed(): one game's unreachable repo
// must not stop the other games from deploying.
function gameFailures(result: PreflightResult): number {
  return (result.games ?? []).reduce((n, g) => n + g.checks.filter((c) => !c.ok).length, 0);
}

export function preflightSummary(): PreflightSummary {
  const result = state.preflight;
  if (!result) return { status: "checking", issues: 0, blocking: 0 };
  const blocking = result.wslBlocking ? 1 : result.checks.filter((c) => !c.ok).length;
  const issues = blocking + (result.wslBlocking ? 0 : gameFailures(result));
  return { status: issues === 0 ? "ok" : "fail", issues, blocking };
}

function issuesText(n: number): string {
  return `${n} issue${n === 1 ? "" : "s"}`;
}

// The small "● All checks pass" / "● 2 issues" button. Opens the System sheet.
export function createHealthChip(onOpen: () => void): { el: HTMLButtonElement; render: () => void } {
  const chip = el("button", "health-chip");
  chip.type = "button";
  chip.dataset.action = "system";
  const dot = el("span", "dot");
  const text = el("span", "health-text");
  chip.append(dot, text, icon("chevron", "icon chevron"));
  chip.onclick = onOpen;
  function render() {
    const s = preflightSummary();
    dot.className = `dot ${s.status === "ok" ? "ok" : s.status === "fail" ? "fail" : "pending"}`;
    chip.classList.toggle("fail", s.status === "fail");
    text.textContent = s.status === "checking" ? "Checking prerequisites…" : s.status === "ok" ? "All checks pass" : `Prerequisites: ${issuesText(s.issues)}`;
    chip.title = "Prerequisites, server status and app settings";
  }
  render();
  return { el: chip, render };
}

// Shown above the selected game while a tool-wide check fails, since that
// blocks every Deploy/Redeploy/Teardown button below it.
export function createPrereqBanner(onOpen: () => void): { el: HTMLElement; render: () => void } {
  const banner = el("div", "callout danger prereq-banner");
  banner.setAttribute("role", "alert");
  const text = el("div", "callout-text");
  const view = button("View checks", { variant: "secondary" });
  view.onclick = onOpen;
  banner.append(icon("alert", "icon callout-icon"), text, view);
  function render() {
    const s = preflightSummary();
    banner.hidden = s.blocking === 0;
    const strong = el("strong", undefined, `Prerequisites: ${issuesText(s.blocking)}.`);
    text.replaceChildren(strong, document.createTextNode(" Deploying, redeploying and tearing down are blocked until they're fixed."));
  }
  render();
  return { el: banner, render };
}

// The check list itself, for the System sheet.
export function createPreflightPanel(): { el: HTMLElement; recheck: HTMLButtonElement; render: () => void } {
  const list = el("div", "prereq-list");

  const refreshButton = button("Re-check", { variant: "secondary", icon: "refresh" });
  refreshButton.onclick = () => void refresh();

  // Games whose group the operator has expanded, kept across re-renders
  // (render() rebuilds the list from scratch each time).
  const openGames = new Set<string>();

  async function refresh() {
    refreshButton.disabled = true;
    try {
      state.preflight = await runPreflightChecks();
    } finally {
      refreshButton.disabled = false;
    }
    render();
    notify();
  }

  function render() {
    const result = state.preflight;
    list.replaceChildren();
    if (!result) {
      list.append(el("p", "hint", "Checking prerequisites…"));
      return;
    }

    if (result.wslBlocking) {
      const row = checkRow({ name: "WSL", ok: false, detail: "WSL is required on Windows and was not found." });
      list.append(row, el("p", "hint", result.checks[0]?.detail ?? ""));
      return;
    }

    const tools = el("div", "check-group");
    for (const check of result.checks) tools.appendChild(checkRow(check));
    list.appendChild(tools);

    // One expandable group per game, collapsed unless something in it failed
    // (or the operator opened it), so a long list of healthy repos stays quiet.
    if ((result.games ?? []).length > 0) list.appendChild(el("h4", "subhead", "Game repositories"));
    for (const game of result.games ?? []) {
      const bad = game.checks.filter((c) => !c.ok).length;
      const group = el("details", "prereq-game");
      group.open = bad > 0 || openGames.has(game.game);
      group.ontoggle = () => {
        if (group.open) openGames.add(game.game);
        else openGames.delete(game.game);
      };
      const heading = el("summary");
      heading.append(
        el("span", `mark ${bad === 0 ? "ok" : "fail"}`, bad === 0 ? "✓" : "✗"),
        el("strong", undefined, game.game),
        el("span", "prereq-game-note", bad === 0 ? "repos reachable" : `${bad} repo problem${bad > 1 ? "s" : ""} — other games are unaffected`),
      );
      group.appendChild(heading);
      for (const check of game.checks) group.appendChild(checkRow(check));
      list.appendChild(group);
    }
  }

  function checkRow(check: { name: string; ok: boolean; detail: string }): HTMLElement {
    const row = el("div", `check-row ${check.ok ? "ok" : "fail"}`);
    row.append(el("span", `mark ${check.ok ? "ok" : "fail"}`, check.ok ? "✓" : "✗"));
    const text = el("div", "check-text");
    text.append(el("strong", undefined, check.name), el("span", "check-detail", check.detail));
    row.append(text);
    return row;
  }

  void refresh();
  render();
  return { el: list, recheck: refreshButton, render };
}
