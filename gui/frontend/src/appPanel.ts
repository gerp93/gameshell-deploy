import { checkGameStatus, getOpsDir, listGameStatuses, listGames, loadDeployConf, loadSettings, selectApp, type StatusResult } from "./api";
import { refreshCodeCheck } from "./codeCheck";
import { state, notify, runningKind } from "./state";
import { tagForGame } from "./uptime";
import { button, iconButton, matchesNarrow } from "./ui";
import { icon } from "./icons";

// Re-reads deploy.conf and the record of where the game is deployed, which a
// finished deploy or teardown changes (create.sh writes games/APP/deployed-to,
// delete.sh removes it). Only the selected game's screen state is updated.
export async function refreshDeployConf(appName: string): Promise<void> {
  try {
    const result = await loadDeployConf(state.opsDir, appName);
    if (state.appName !== appName) return;
    state.deployConfFound = result.found;
    state.deployConf = result.found ? result.conf : null;
  } catch {
    // Keep what is on screen; the status check that follows reports real problems.
  }
}

// Re-checks Digital Ocean status for the currently selected game — exported
// so deployPanel/teardownPanel can call it once a run finishes, since a
// deploy/teardown changes whether the other panel should be enabled.
export async function refreshStatus(): Promise<void> {
  if (!state.deployConfFound || !state.deployConf?.appName) {
    state.status = null;
    state.codeCheck = null;
    return;
  }
  state.status = await checkGameStatus(state.opsDir, state.appName);
  // Whether there's undeployed code depends on whether an app exists, so
  // every status refresh (game selected, run finished) re-asks. Not awaited:
  // it makes network calls and shouldn't hold up showing the game.
  void refreshCodeCheck();
}

// Refreshes the sidebar tags: every game's Digital Ocean status from one pair
// of doctl calls. Only the latest request's answer is applied, so a slow call
// can't overwrite a newer one. A failure keeps the previous tags — the
// Prerequisites panel is what reports a broken doctl.
let statusRequest = 0;
let statusesFetchedAt = 0;
export async function refreshAllStatuses(): Promise<void> {
  if (!state.opsDir || state.games.length === 0) {
    state.gameStatuses = [];
    return;
  }
  const request = ++statusRequest;
  try {
    const result = await listGameStatuses(state.opsDir, state.games);
    if (request !== statusRequest) return;
    state.gameStatuses = result;
    statusesFetchedAt = Date.now();
    notify();
  } catch {
    // keep what's showing
  }
}

// True when the sidebar tags are older than maxAgeMs — lets a window-focus
// refresh skip the doctl calls when nothing has had time to change.
export function statusesStale(maxAgeMs: number): boolean {
  return Date.now() - statusesFetchedAt > maxAgeMs;
}

// Re-checks status a few seconds after a run finishes. Both panels write an
// optimistic status the moment their script exits (deploy → deployed,
// teardown → not deployed) because DO's list endpoints lag several seconds
// behind reality. That write is a prediction, though, and if anything about
// it is wrong the UI stays wrong until the operator reselects the game —
// which is how a finished teardown can sit there still offering Teardown.
// This reconciles against the real API once the lag has passed.
//
// A single disagreeing read isn't trusted on its own: DO's list endpoints
// can lag in EITHER direction — a just-deleted droplet/app can still show
// up as existing for a few seconds too, not just a just-created one being
// missing. Trusting the first disagreement outright is what made a
// successful teardown flip back to showing Teardown a few seconds later,
// even though the optimistic "not deployed" was the correct answer and DO
// just hadn't caught up to its own deletion yet. Requiring two consecutive
// disagreeing reads, spaced delayMs apart, filters that out while still
// self-healing a genuinely wrong optimistic value (which keeps disagreeing).
export function scheduleStatusReconcile(appName: string, delayMs = 6000): void {
  const deployed = (s: StatusResult) => s.dropletExists || s.appExists;

  async function probe(): Promise<StatusResult | null> {
    // Skip if the operator moved on, or a new run started — that run now
    // owns this game's status and will reconcile when it finishes.
    if (state.appName !== appName || runningKind(appName) || !state.deployConf?.appName) return null;
    try {
      return await checkGameStatus(state.opsDir, appName);
    } catch {
      return null; // a failed re-check shouldn't clobber the optimistic value
    }
  }

  setTimeout(() => {
    void (async () => {
      const optimistic = state.status;
      const first = await probe();
      if (!first) return;
      if (!optimistic || deployed(first) === deployed(optimistic)) {
        // Agrees (or there was nothing to compare against) — safe to apply
        // immediately, this also picks up incidental changes like a
        // just-assigned app URL.
        state.status = first;
        notify();
        return;
      }

      // Disagrees with the optimistic value — could be genuine staleness,
      // or DO's list API still catching up to the create/delete that just
      // happened. Check again before trusting it.
      await new Promise((resolve) => setTimeout(resolve, delayMs));
      const second = await probe();
      if (!second) return;
      if (deployed(second) === deployed(first)) {
        // Two consecutive reads agree with each other, and both disagree
        // with the optimistic value — it really was wrong.
        state.status = second;
        notify();
      }
      // Otherwise: the second read no longer agrees with the first either
      // (still settling) — leave the optimistic value in place rather than
      // act on an unstable reading. A later manual refresh/reselect will
      // pick up wherever it lands.
    })();
  }, delayMs);
}

// Re-lists games/ and updates state.games — exported so configForm (after
// creating a brand new game's deploy.conf) and gameHeader (after deleting
// one) can refresh the sidebar without reaching into its closure directly.
// clearSelectionIfGone drops the current selection if it's no longer on
// disk, e.g. after a manual refresh finds the folder deleted out from under
// the app, or right after this app deletes it itself.
export async function refreshGames(clearSelectionIfGone = false): Promise<void> {
  if (!state.opsDir) return;
  state.games = await listGames(state.opsDir);
  if (clearSelectionIfGone && state.appName && !state.games.includes(state.appName)) {
    state.appName = "";
    state.deployConfFound = false;
    state.deployConf = null;
    state.status = null;
  }
  notify();
  void refreshAllStatuses();
}

// The sidebar: the tool's status (health, spend) on top, then the games under
// games/ with a "New game" form. Selecting a game loads its deploy.conf and DO
// status; the main content area (see localApp.ts) reacts to state.appName
// changing. On a phone this is the first screen, and picking a game opens it.
export function createAppPanel(statusNodes: HTMLElement[]): { el: HTMLElement; render: () => void } {
  const el = document.createElement("aside");
  el.className = "sidebar";
  el.setAttribute("aria-label", "Games");

  const statusBlock = document.createElement("div");
  statusBlock.className = "sidebar-status";
  statusBlock.append(...statusNodes);

  const headingRow = document.createElement("div");
  headingRow.className = "sidebar-heading-row";
  const heading = document.createElement("h2");
  heading.className = "sidebar-heading";
  heading.textContent = "Games";
  const refreshButton = iconButton("refresh", "Refresh game list");
  refreshButton.onclick = () => void refreshGames(true);
  const newButton = button("New", { variant: "secondary", icon: "plus", title: "Add a new game" });
  newButton.classList.add("small");
  newButton.dataset.action = "new-game";
  headingRow.append(heading, refreshButton, newButton);

  const list = document.createElement("div");
  list.className = "game-list";

  // "New game": a name for the games/ folder, then the Config tab opens to
  // fill in its deploy.conf.
  const newWrap = document.createElement("div");
  newWrap.className = "sidebar-new";
  newWrap.hidden = true;
  const newLabel = document.createElement("label");
  newLabel.className = "field-label";
  newLabel.textContent = "New game folder name";
  const newNameInput = document.createElement("input");
  newNameInput.placeholder = "my-game";
  newNameInput.autocomplete = "off";
  newNameInput.spellcheck = false;
  newNameInput.setAttribute("autocapitalize", "off");
  newLabel.htmlFor = newNameInput.id = "new-game-name";
  const newRow = document.createElement("div");
  newRow.className = "row";
  const useNewButton = button("Create", {});
  const cancelNewButton = button("Cancel", { variant: "secondary" });
  newRow.append(useNewButton, cancelNewButton);
  newWrap.append(newLabel, newNameInput, newRow);
  const showNew = (show: boolean) => {
    newWrap.hidden = !show;
    newButton.hidden = show;
    if (show) newNameInput.focus();
    else newNameInput.value = "";
  };
  newButton.onclick = () => showNew(true);
  cancelNewButton.onclick = () => showNew(false);
  const submitNew = () => {
    const name = newNameInput.value.trim();
    if (!name) return;
    showNew(false);
    // A new game has no deploy.conf yet: start on the Config tab.
    state.activeTab = "config";
    void openGame(name);
  };
  useNewButton.onclick = submitNew;
  newNameInput.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      submitNew();
    } else if (e.key === "Escape") {
      showNew(false);
    }
  };

  const errorBox = document.createElement("div");
  errorBox.className = "sidebar-error";

  el.append(statusBlock, headingRow, newWrap, list, errorBox);

  function renderList() {
    list.innerHTML = "";
    if (state.games.length === 0) {
      const empty = document.createElement("div");
      empty.className = "empty-list";
      empty.textContent = state.opsDir ? "No games yet. Add one with New." : "";
      list.appendChild(empty);
      return;
    }
    for (const name of state.games) {
      const item = document.createElement("button");
      item.type = "button";
      const active = name === state.appName;
      item.className = "game-item" + (active ? " active" : "");
      if (active) item.setAttribute("aria-current", "true");
      // Deployed / down / partial, with how long it's been up. A game with a
      // script in flight shows that instead, so a deploy left running in the
      // background is visible from the list rather than only after selecting it.
      const tag = tagForGame(name);
      const dot = document.createElement("span");
      dot.className = `status-dot status-${tag.kind}`;
      dot.title = tag.title;
      const text = document.createElement("span");
      text.className = "game-item-text";
      const nameLine = document.createElement("span");
      nameLine.className = "game-item-name";
      nameLine.textContent = name;
      text.appendChild(nameLine);
      if (tag.label) {
        const tagLine = document.createElement("span");
        tagLine.className = `game-item-tag game-item-tag-${tag.kind}`;
        tagLine.textContent = (tag.kind === "over" || tag.kind === "partial" ? "⚠ " : "") + tag.label;
        tagLine.title = tag.title;
        text.appendChild(tagLine);
      }
      const kind = runningKind(name);
      item.title = kind ? (kind === "create" ? "Deploying…" : kind === "redeploy" ? "Redeploying…" : "Tearing down…") : tag.title;
      item.append(dot, text, icon("chevron", "icon game-item-chevron"));
      item.onclick = () => void openGame(name);
      list.appendChild(item);
    }
  }

  // A game picked by the operator: select it and, on a phone, open its screen
  // (with a history entry, so the system's back gesture returns to the list).
  async function openGame(appName: string) {
    if (matchesNarrow() && state.view !== "game") {
      history.pushState({ gsdView: "game" }, "");
    }
    state.view = "game";
    window.scrollTo(0, 0);
    await chooseApp(appName);
  }

  async function chooseApp(appName: string) {
    state.appName = appName;
    // Never carry a Teardown selection over to another game.
    state.manageMode = "redeploy";
    state.loadingGame = true;
    notify();
    try {
      await selectApp(appName);
      const result = await loadDeployConf(state.opsDir, appName);
      state.deployConfFound = result.found;
      state.deployConf = result.found ? result.conf : null;
      await refreshStatus();
      if (!state.games.includes(appName)) {
        await refreshGames();
      } else {
        renderList();
      }
    } finally {
      state.loadingGame = false;
      notify();
    }
  }

  void (async () => {
    try {
      state.opsDir = await getOpsDir();
    } catch (err) {
      errorBox.textContent = String(err);
      newButton.hidden = true;
      notify();
      return;
    }
    await refreshGames();
    const s = await loadSettings();
    if (s.lastAppName) {
      await chooseApp(s.lastAppName);
    }
    notify();
  })();

  return {
    el,
    render: () => {
      renderList();
    },
  };
}
