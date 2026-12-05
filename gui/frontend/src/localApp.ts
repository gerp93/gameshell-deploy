import { IS_WEB, getConnection, openOpsDir, selectScope } from "./api";
import { createAppControls } from "./appControls";
import { createAppHeader } from "./appHeader";
import { createHealthChip, createPreflightPanel, createPrereqBanner } from "./preflightPanel";
import { createSecretsPanel } from "./secretsPanel";
import { createReaperPanel } from "./reaperPanel";
import { createAppPanel, refreshAllStatuses, statusesStale } from "./appPanel";
import { createGameHeader } from "./gameHeader";
import { createConfigForm } from "./configForm";
import { createDeployPanel } from "./deployPanel";
import { createTeardownPanel } from "./teardownPanel";
import { createRedeployPanel } from "./redeployPanel";
import { createCodeBanner } from "./codeBanner";
import { createManageSwitch } from "./manageSwitch";
import { createFunnelPanel } from "./funnelPanel";
import { startCodeCheckPolling } from "./codeCheck";
import { createTabs } from "./tabs";
import { createThemeSwitcher } from "./themeSwitcher";
import { createSpinner } from "./spinner";
import { createSpendBadge } from "./spendBadge";
import { createSystemSheet, settingRow } from "./systemSheet";
import { initRunTracking, onFinish } from "./runTracking";
import { state, subscribe, isDeployed, runningKind, hasFailedExit } from "./state";
import { button, el, iconButton } from "./ui";
import { icon } from "./icons";

initRunTracking();
startCodeCheckPolling();

const app = document.getElementById("app")!;

// --- System sheet: checks, server panels, the app's own settings ------------

const preflight = createPreflightPanel();
const secretsPanel = createSecretsPanel();
const reaperPanel = createReaperPanel();

const openFolderButton = button("Open data folder", { variant: "secondary", icon: "folder" });
openFolderButton.disabled = true;
openFolderButton.onclick = () => void openOpsDir(state.opsDir);

const sheetControls = createAppControls();
const system = createSystemSheet({
  preflight,
  secrets: secretsPanel.el,
  reaper: reaperPanel.el,
  app: [
    settingRow("Theme", createThemeSwitcher(), "shell-owned"),
    settingRow("Version", sheetControls.versionLabel, "shell-owned"),
    settingRow("Updates", sheetControls.updateButton, "desktop-only"),
    settingRow("Games and backups", openFolderButton, "desktop-only"),
  ],
});
const openSystem = () => system.open();

// --- header ------------------------------------------------------------------

// On a wide window the theme, version and update check sit in the header too;
// on a phone they are only in the System sheet, so the header stays one line.
const { versionLabel, updateButton } = createAppControls();
const headerTheme = createThemeSwitcher();
for (const node of [headerTheme, versionLabel, updateButton]) node.classList.add("wide-only");
const settingsButton = iconButton("settings", "System and settings");
settingsButton.dataset.action = "system";
settingsButton.onclick = openSystem;
const header = createAppHeader([headerTheme, versionLabel, updateButton, settingsButton]);

// --- fallback notice ---------------------------------------------------------

// With a deploy server saved, this computer is only a fallback (see
// localFallback.ts). Its games/ and backups are its own, so say so the whole
// time it is the scope, not only in the dialog where it was switched on.
const fallbackBanner = el("div", "mode-banner");
fallbackBanner.hidden = true;
if (!IS_WEB) {
  void getConnection()
    .then((info) => {
      if (info.scope !== "local" || info.servers.length === 0) return;
      const names = info.servers.map((s) => s.name).join(", ");
      const text = el("div", "mode-banner-text");
      text.append(
        el("strong", undefined, "Fallback: deploying from this computer."),
        document.createTextNode(
          ` Its game settings and backups are separate from ${names} and are not synced — keep them in step before you deploy from here.`,
        ),
      );
      fallbackBanner.append(icon("monitor", "icon callout-icon"), text);
      if (info.servers.length === 1) {
        const go = button(`Switch to ${info.servers[0].name}`, { variant: "secondary", icon: "server" });
        go.onclick = () => void selectScope(info.servers[0].id).then(() => window.location.assign("/"));
        fallbackBanner.append(go);
      }
      fallbackBanner.hidden = false;
    })
    .catch(() => {});
}

// --- games list + selected game ----------------------------------------------

const layout = el("div", "app-layout");

const healthChip = createHealthChip(openSystem);
const sidebar = createAppPanel([healthChip.el, createSpendBadge()]);

const main = el("main", "main-content");
const mainInner = el("div", "main-inner");
main.append(mainInner);

const gameHeader = createGameHeader();
const prereqBanner = createPrereqBanner(openSystem);
const configForm = createConfigForm();
const deploy = createDeployPanel();
const teardown = createTeardownPanel();
const redeploy = createRedeployPanel();
const codeBanner = createCodeBanner();
const manageSwitch = createManageSwitch();
const funnel = createFunnelPanel();

// A deployed game picks Redeploy or Teardown with the switch on top; only the
// chosen form is shown, so the two sets of fields are never conflated.
const actionTabContent = el("div", "action-tab");
actionTabContent.append(funnel.el, manageSwitch.el, deploy.el, redeploy.el, teardown.el);

const tabs = createTabs(
  [
    {
      id: "action",
      // While a script is running the label names what's happening, so the
      // in-progress state is visible without opening the tab.
      label: () => {
        const kind = runningKind(state.appName);
        if (kind === "create") return "Deploying…";
        if (kind === "delete") return "Tearing down…";
        if (kind === "redeploy") return "Redeploying…";
        // Failed create with leftover resources: stay on Deploy so the log
        // is what you see, not an empty Teardown form.
        if (hasFailedExit("create", state.appName)) return "Deploy";
        // A deployed game offers both Redeploy and Teardown on this tab.
        return isDeployed() === true ? "Manage" : "Deploy";
      },
      busy: () => runningKind(state.appName) !== null,
      el: actionTabContent,
      visible: () => state.deployConfFound,
    },
    { id: "config", label: () => "Config", el: configForm.el },
  ],
  () => state.activeTab,
  (id) => {
    state.activeTab = id as "config" | "action";
  },
);

const loadingSpinner = createSpinner("Loading game…");
loadingSpinner.style.display = "none";

tabs.el.style.display = "none";
mainInner.append(gameHeader.el, prereqBanner.el, codeBanner.el, loadingSpinner, tabs.el);
layout.append(sidebar.el, main);
app.append(header, fallbackBanner, layout, system.el);

// --- phone: list ⇄ game --------------------------------------------------------

// On a narrow screen the games list and the selected game are two screens, not
// two columns: picking a game opens it, and Back (the button, or the system's
// back gesture) returns to the list. A wide window shows both and ignores this.
window.addEventListener("popstate", () => {
  if (state.view === "game") {
    state.view = "list";
    render();
  }
});

// Uptimes are computed from timestamps, so they only need repainting, not
// re-fetching, to keep counting up. Only the two places that show them are
// redrawn — a full notify() would redraw every panel once a minute.
setInterval(() => {
  sidebar.render();
  gameHeader.render();
}, 60 * 1000);

// Whether games are up or down changes outside this app too (a CLI deploy, a
// teardown elsewhere), so re-ask periodically and when the window regains
// focus after a while away.
setInterval(() => void refreshAllStatuses(), 5 * 60 * 1000);
window.addEventListener("focus", () => {
  if (statusesStale(60 * 1000)) void refreshAllStatuses();
});
// A run that finishes while another game is selected changes that game's tag,
// and the selected-game status doesn't cover it. Digital Ocean's list lags a
// few seconds behind a create/delete, so wait before asking.
for (const kind of ["create", "delete", "redeploy"] as const) {
  onFinish(kind, () => setTimeout(() => void refreshAllStatuses(), 8000));
}

function render(): void {
  openFolderButton.disabled = !state.opsDir;
  layout.dataset.view = state.appName && state.view === "game" ? "game" : "list";
  layout.classList.toggle("has-game", Boolean(state.appName));
  loadingSpinner.style.display = state.loadingGame ? "flex" : "none";
  tabs.el.style.display = state.appName && !state.loadingGame ? "" : "none";
  healthChip.render();
  prereqBanner.el.style.display = state.appName ? "" : "none";
  prereqBanner.render();
  if (!state.appName) prereqBanner.el.hidden = true;
  sidebar.render();
  gameHeader.render();
  codeBanner.render();
  tabs.render();
  configForm.render();
  // deploy/teardown each re-point their log pane at state.appName on every
  // render (see logPane.showGame) — a game deploying in the background
  // keeps streaming into its own history even while another game is shown.
  manageSwitch.render();
  deploy.render();
  redeploy.render();
  teardown.render();
  funnel.render();
}

subscribe(render);
