import { deleteGame, openURL, renameGame, selectApp } from "./api";
import { refreshGames } from "./appPanel";
import { state, notify, runningKind } from "./state";
import { busyLabel, formatDuration, isOverLimit, maxUptimeHours, uptimeMs } from "./uptime";
import { button, createMenu, el as make, iconButton } from "./ui";
import { icon } from "./icons";

// The selected game's name + deployed/not-deployed pill, shown above the
// Config/Deploy tabs. Also owns the "Delete game" action — it's the one
// place that always shows which game is selected and its deployed state,
// so it's where the delete confirmation lives too.
export function createGameHeader(): { el: HTMLElement; render: () => void } {
  const el = document.createElement("div");
  el.className = "game-header";

  const hint = make("div", "empty-state");
  hint.append(
    make("span", "empty-state-mark"),
    make("h2", undefined, "No game selected"),
    make("p", undefined, "Pick a game from the list to deploy, redeploy or tear it down, or add a new one with New."),
  );
  hint.firstElementChild!.append(icon("rocket"));

  // Phone only (hidden by CSS on a wide window): back to the games list.
  const backButton = iconButton("back", "All games", "icon-button back-button");
  backButton.dataset.action = "back";
  backButton.onclick = () => {
    if (history.state?.gsdView === "game") history.back();
    else {
      state.view = "list";
      notify();
    }
  };

  const titleRow = document.createElement("div");
  titleRow.className = "game-header-title";
  const title = document.createElement("h2");
  const pill = document.createElement("span");
  // "Up 3h 12m", or a warning once it's past MAX_UPTIME_HOURS.
  const uptime = document.createElement("span");
  uptime.className = "game-uptime";

  // Rename and Delete are rare, and Delete is destructive: they live in the
  // "⋯" menu rather than as buttons beside Open app.
  const menu = createMenu("More actions for this game", [
    { text: "Rename folder…", icon: "edit", onclick: () => startRename() },
    { text: "Delete game…", icon: "trash", danger: true, onclick: () => showConfirm() },
  ]);

  // Shown only once a deploy has an ingress URL assigned. Opened via the Go
  // side rather than an <a href> — this is a webview, so a plain link would
  // navigate the app's own window instead of the operator's browser.
  const openAppButton = button("Open app", { variant: "secondary", icon: "external" });
  openAppButton.onclick = () => {
    const url = state.status?.appURL;
    if (url) void openURL(url);
  };

  // Rename edits the games/ folder name only — deploy.conf's APP_NAME, which
  // names the actual DO droplet/app, stays put and is edited in the Config
  // tab. Clicking the title itself starts the edit, with the button as the
  // discoverable affordance for that.
  title.style.cursor = "pointer";
  title.title = "Click to rename";
  title.onclick = () => startRename();

  const renameInput = document.createElement("input");
  renameInput.style.display = "none";
  renameInput.style.maxWidth = "18rem";
  renameInput.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      void commitRename();
    } else if (e.key === "Escape") {
      cancelRename();
    }
  };

  const renameSave = document.createElement("button");
  renameSave.type = "button";
  renameSave.textContent = "Save";
  renameSave.onclick = () => void commitRename();
  const renameCancel = document.createElement("button");
  renameCancel.type = "button";
  renameCancel.className = "secondary";
  renameCancel.textContent = "Cancel";
  renameCancel.onclick = () => cancelRename();

  const actions = document.createElement("div");
  actions.className = "game-header-actions";
  actions.append(openAppButton, menu.el);

  const renameActions = document.createElement("div");
  renameActions.className = "game-header-actions";
  renameActions.style.display = "none";
  renameActions.append(renameSave, renameCancel);

  const renameError = document.createElement("div");
  renameError.className = "status-line";

  const titleText = make("div", "game-title-text");
  const meta = make("div", "game-meta");
  meta.append(pill, uptime);
  titleText.append(title, renameInput, meta);
  titleRow.append(backButton, titleText, actions, renameActions);

  let renaming = false;

  function startRename() {
    renaming = true;
    renameInput.value = state.appName;
    renameError.textContent = "";
    applyRenameVisibility();
    renameInput.focus();
    renameInput.select();
  }

  function cancelRename() {
    renaming = false;
    renameError.textContent = "";
    applyRenameVisibility();
  }

  function applyRenameVisibility() {
    title.style.display = renaming ? "none" : "";
    renameInput.style.display = renaming ? "" : "none";
    actions.style.display = renaming ? "none" : "";
    renameActions.style.display = renaming ? "" : "none";
  }

  async function commitRename() {
    const newName = renameInput.value.trim();
    if (!newName || newName === state.appName) {
      cancelRename();
      return;
    }
    renameSave.disabled = true;
    renameError.textContent = "";
    try {
      await renameGame(state.opsDir, state.appName, newName);
      state.appName = newName;
      // Persist it as the last-used game so a restart doesn't reopen the
      // name that no longer exists.
      await selectApp(newName);
      renaming = false;
      await refreshGames();
    } catch (err) {
      renameError.textContent = `Error: ${err instanceof Error ? err.message : String(err)}`;
    } finally {
      renameSave.disabled = false;
      applyRenameVisibility();
      notify();
    }
  }

  // The URL itself, on its own line so it's readable and copyable rather
  // than only reachable through the button.
  const appURLLine = document.createElement("div");
  appURLLine.className = "game-header-url";

  // Confirmation is inline rather than a native confirm() popup, so the
  // warning text (backups included, unrecoverable) is always visible
  // rather than easy to click through without reading.
  const confirmBox = document.createElement("div");
  confirmBox.className = "callout danger confirm-box";
  confirmBox.style.display = "none";
  const confirmText = document.createElement("p");
  const confirmActions = document.createElement("div");
  confirmActions.className = "row";
  const confirmDeleteButton = document.createElement("button");
  confirmDeleteButton.type = "button";
  confirmDeleteButton.className = "danger";
  confirmDeleteButton.textContent = "Delete permanently";
  const cancelButton = document.createElement("button");
  cancelButton.type = "button";
  cancelButton.className = "secondary";
  cancelButton.textContent = "Cancel";
  cancelButton.onclick = () => hideConfirm();
  confirmActions.append(confirmDeleteButton, cancelButton);
  const errorText = document.createElement("div");
  errorText.className = "status-line";
  confirmBox.append(confirmText, confirmActions, errorText);

  // Tracks which game the open confirmation is for, so a render triggered
  // by something unrelated (e.g. a background deploy's log line) doesn't
  // silently dismiss an open confirmation — only switching games does.
  let confirmForApp: string | null = null;

  function showConfirm() {
    confirmForApp = state.appName;
    confirmText.textContent =
      `Permanently delete games/${state.appName}/? This removes deploy.conf and any database ` +
      `backups stored locally for this game. This cannot be undone.`;
    errorText.textContent = "";
    confirmBox.style.display = "";
  }

  function hideConfirm() {
    confirmForApp = null;
    confirmBox.style.display = "none";
    errorText.textContent = "";
  }

  confirmDeleteButton.onclick = async () => {
    const appName = state.appName;
    confirmDeleteButton.disabled = true;
    errorText.textContent = "";
    try {
      await deleteGame(state.opsDir, appName);
      hideConfirm();
      await refreshGames(true);
    } catch (err) {
      errorText.textContent = `Error: ${err instanceof Error ? err.message : String(err)}`;
    } finally {
      confirmDeleteButton.disabled = false;
      notify();
    }
  };

  el.append(hint, titleRow, renameError, appURLLine, confirmBox);

  function render() {
    if (confirmForApp !== null && confirmForApp !== state.appName) hideConfirm();
    const show = Boolean(state.appName);
    hint.style.display = show ? "none" : "";
    titleRow.style.display = show ? "" : "none";
    appURLLine.style.display = show ? "" : "none";
    if (!show) {
      if (renaming) cancelRename();
      return;
    }
    applyRenameVisibility();

    title.textContent = state.appName;
    // state.status still belongs to the previously selected game until
    // loading finishes, so treat it as unknown until then.
    const status = state.loadingGame ? null : state.status;
    const deployed = status ? status.dropletExists || status.appExists : null;
    // A script in flight outranks Digital Ocean's snapshot, which mid-deploy
    // would say "Not deployed" about a game that is being deployed.
    const running = runningKind(state.appName);
    if (running) {
      pill.className = "pill pill-busy";
      pill.textContent = busyLabel(running);
    } else {
      pill.className = deployed === null ? "" : deployed ? "pill pill-deployed" : "pill pill-not-deployed";
      pill.textContent = deployed === null ? "" : deployed ? "Deployed" : "Not deployed";
    }

    const up = uptimeMs(status);
    const limit = maxUptimeHours(state.deployConf?.maxUptimeHours);
    const over = isOverLimit(up, limit);
    // Mid deploy or teardown the clock describes a half-made (or half-gone)
    // droplet, not a running game; a redeploy leaves it meaningful.
    uptime.style.display = up === null || running === "create" || running === "delete" ? "none" : "";
    uptime.className = "game-uptime" + (over ? " game-uptime-over" : "");
    uptime.textContent =
      up === null ? "" : over ? `⚠ Up ${formatDuration(up)} · over the ${limit}h limit` : `Up ${formatDuration(up)}`;
    uptime.title = over
      ? "Still being billed. Tear it down in the Manage tab, or raise MAX_UPTIME_HOURS in Config."
      : status?.holocron
        ? "Time since the game's container was created on the home server. A redeploy doesn't reset it."
        : "Time since the droplet/app was created, per Digital Ocean. A redeploy doesn't reset it.";

    const appURL = state.loadingGame ? "" : state.status?.appURL ?? "";
    openAppButton.style.display = appURL ? "" : "none";
    appURLLine.textContent = appURL;
    appURLLine.hidden = !appURL;

    // Both of these move or destroy games/APP_NAME while a script is reading
    // it. The Go side refuses when DO reports a live droplet/app, but early
    // in a deploy nothing exists yet, so that check would wave it through —
    // block on the run itself, which is the thing actually at risk.
    const busy = runningKind(state.appName) !== null;
    const busyHint = busy ? "Not available while a deploy or teardown is running." : "";
    menu.setDisabled(busy, busyHint);
    title.onclick = busy ? null : () => startRename();
    title.style.cursor = busy ? "default" : "pointer";
    title.title = busy ? busyHint : "Click to rename";
  }

  render();
  return { el, render };
}
