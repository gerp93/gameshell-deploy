import {
  checkHomeServer,
  hasBackups,
  listAvailableRegions,
  listAvailableTiers,
  listSSHKeys,
  loadDeployConf,
  loadSecrets,
  loadSettings,
  openBackupsFolder,
  runCreate,
  saveDeployConf,
  saveSecrets,
  forgetSecrets,
  checkExtraSecret,
  configuredSecretChecks,
  setRememberSecrets,
  type ExtraEnvVar,
  type RegionOption,
  type TierOption,
} from "./api";
import { createLogPane } from "./logPane";
import { refreshStatus, scheduleStatusReconcile } from "./appPanel";
import { state, preflightPassed, isHolocronGame, isDeployed, isGameRunning, hasFailedExit, hasCreateLog, getGameRun, clearGameRun, notify } from "./state";
import { createRunSummary } from "./runSummary";
import { resolveExtraEnvNames } from "./extraEnv";
import { createSecretField, type SecretField } from "./secretField";
import { actionBar, choice, createOverrideMarker, el as make, fieldLabel, section } from "./ui";
import { icon } from "./icons";

export function createDeployPanel(): { el: HTMLElement; render: () => void } {
  const el = document.createElement("div");
  el.className = "panel deploy-panel";
  // Worded per target in render() below.
  const introHint = document.createElement("p");
  introHint.className = "panel-intro";

  // Target override: preselected from deploy.conf's TARGET, but the operator can
  // pick the other one for this deploy. It goes to create.sh as --target, which
  // never rewrites deploy.conf. Redeploy, Teardown and the deployed/not-deployed
  // status all read deploy.conf's TARGET though, so once the deploy succeeds the
  // panel saves the target it deployed to (see adoptTarget below) — otherwise a
  // game deployed to the other target reads "Not deployed" and Teardown would
  // aim at the wrong place.
  const targetWrap = document.createElement("div");
  targetWrap.className = "field";
  const targetSelect = document.createElement("select");
  targetSelect.id = "deploy-target";
  const targetLabel = fieldLabel("Deploy to", "", targetSelect.id);
  const targetMarker = createOverrideMarker(() => {
    targetSelect.value = savedTarget();
    void render();
  });
  const targetLabelRow = make("div", "field-label-row");
  targetLabelRow.append(targetLabel, targetMarker.el);
  for (const [value, text] of [
    ["digitalocean", "Digital Ocean"],
    ["holocron", "Home server (Holocron)"],
  ]) {
    const opt = document.createElement("option");
    opt.value = value;
    opt.textContent = text;
    targetSelect.appendChild(opt);
  }
  targetSelect.onchange = () => void render();
  const targetHint = document.createElement("div");
  targetHint.className = "hint";
  const targetStatus = document.createElement("div");
  targetStatus.className = "status-line";
  targetStatus.className = "field-error";
  targetWrap.append(targetLabelRow, targetSelect, targetHint, targetStatus);
  // The target each game's running deploy was started with when it differs from
  // deploy.conf's, until that deploy finishes.
  const pendingTarget = new Map<string, string>();
  // Records a successful deploy's target in deploy.conf, so that everything keyed
  // off TARGET (status, Redeploy, Teardown, Funnel) finds the deployment. Returns
  // an error message, or "" when saved.
  async function adoptTarget(appName: string, target: string): Promise<string> {
    try {
      const res = await loadDeployConf(state.opsDir, appName);
      if (!res.found) return "deploy.conf is gone";
      const conf = { ...res.conf, target: target === "holocron" ? "holocron" : "" };
      await saveDeployConf(state.opsDir, appName, conf);
      if (state.appName === appName) {
        state.deployConf = conf;
        state.deployConfFound = true;
      }
      return "";
    } catch (err) {
      return err instanceof Error ? err.message : String(err);
    }
  }
  // The game + saved target the select was last preselected for, and the state
  // of the home-server ssh check (only run when the override picks the home
  // server for a game saved as Digital Ocean — the Prerequisites bar covers
  // games saved as home-server).
  let targetFor = "";
  let homeCheck: { ok: boolean; detail: string } | "checking" | null = null;

  function savedTarget(): "digitalocean" | "holocron" {
    return isHolocronGame() ? "holocron" : "digitalocean";
  }
  function deployHolocron(): boolean {
    return targetSelect.value === "holocron";
  }
  // What create.sh gets as --target: empty unless the operator picked something
  // other than the saved target, so an untouched form behaves exactly as before.
  function targetOverride(): string {
    return targetSelect.value !== savedTarget() ? targetSelect.value : "";
  }
  // Re-preselects the saved target when the game (or its saved target) changes.
  function syncTarget() {
    const key = `${state.appName}\0${savedTarget()}`;
    if (key === targetFor) return;
    targetFor = key;
    targetSelect.value = savedTarget();
    homeCheck = null;
  }
  // Explains the override and returns why the deploy can't start with it, or "".
  function renderTarget(): string {
    const override = targetOverride();
    const saved = savedTarget() === "holocron" ? "the home server" : "Digital Ocean";
    targetMarker.set(override !== "", saved, true);
    const picked = override === "holocron" ? "the home server" : "Digital Ocean";
    targetHint.textContent = override
      ? `deploy.conf says ${saved}. Once this deploy succeeds, TARGET is switched to ${picked} so Redeploy, Tear down and the status follow it.`
      : "Pick the other destination to deploy there instead. Config's TARGET follows once the deploy succeeds.";

    let blocked = "";
    if (override === "holocron") {
      if (!state.deployConf?.holocronHostPort?.trim()) {
        blocked = "HOLOCRON_HOST_PORT isn't set for this game. Set it in the Config tab (and save), or deploy to Digital Ocean.";
      } else if (homeCheck === null) {
        homeCheck = "checking";
        void checkHomeServer()
          .then((r) => (homeCheck = r))
          .catch((err) => (homeCheck = { ok: false, detail: err instanceof Error ? err.message : String(err) }))
          .then(() => void render());
      }
      const check = homeCheck as typeof homeCheck; // widened: the .then above reassigns it
      if (!blocked && check === "checking") blocked = "Checking the home server…";
      else if (!blocked && check && check !== "checking" && !check.ok) blocked = `Home server (ssh) — ${check.detail}`;
    } else {
      homeCheck = null;
    }
    targetStatus.textContent = blocked;
    return blocked;
  }

  const sshKeyWrap = document.createElement("div");
  sshKeyWrap.className = "field";
  const sshKeySelect = document.createElement("select");
  sshKeySelect.id = "deploy-ssh-key";
  const sshKeyLabel = fieldLabel("SSH key", "", sshKeySelect.id);
  const sshKeyRow = document.createElement("div");
  sshKeyRow.className = "row nowrap";
  const refreshKeysButton = document.createElement("button");
  refreshKeysButton.type = "button";
  refreshKeysButton.className = "secondary";
  refreshKeysButton.textContent = "Refresh";
  refreshKeysButton.onclick = () => void refreshKeys();
  sshKeyRow.append(sshKeySelect, refreshKeysButton);
  const sshKeyHint = document.createElement("div");
  sshKeyHint.className = "hint";
  sshKeyWrap.append(sshKeyLabel, sshKeyRow, sshKeyHint);
  let keysLoadedForOpsDir = "";

  // Region override: defaults to deploy.conf's DROPLET_REGION, but since
  // the tier sizes aren't sold everywhere (and the nyc3 default sells none
  // of them), the operator needs to be able to pick another region without
  // leaving the Deploy tab. Passed to create.sh as --region, which never
  // rewrites deploy.conf — the Config tab is still where it's made permanent.
  const regionWrap = document.createElement("div");
  regionWrap.className = "field";
  const regionSelect = document.createElement("select");
  regionSelect.id = "deploy-region";
  const regionLabel = fieldLabel("Region", "", regionSelect.id);
  const regionMarker = createOverrideMarker(() => {
    regionSelect.value = configuredRegion();
    renderRegionMarker();
    void refreshTiers();
  });
  const regionLabelRow = make("div", "field-label-row");
  regionLabelRow.append(regionLabel, regionMarker.el);
  const regionRow = document.createElement("div");
  regionRow.className = "row";
  regionSelect.onchange = () => {
    renderRegionMarker();
    void refreshTiers();
  };
  function configuredRegion(): string {
    return state.deployConf?.dropletRegion?.trim() || "nyc3";
  }
  function renderRegionMarker() {
    const loaded = regionSelect.options.length > 0;
    regionMarker.el.hidden = !loaded;
    regionMarker.set(loaded && regionSelect.value !== configuredRegion(), configuredRegion());
  }
  regionRow.append(regionSelect);
  const regionStatus = document.createElement("div");
  regionStatus.className = "hint";
  regionWrap.append(regionLabelRow, regionRow, regionStatus);

  const tierWrap = document.createElement("div");
  tierWrap.className = "field";
  const tierLabel = fieldLabel("Price tier");
  const tierLabelRow = document.createElement("div");
  tierLabelRow.className = "field-label-row";
  const refreshTiersButton = document.createElement("button");
  refreshTiersButton.type = "button";
  refreshTiersButton.className = "link-button";
  refreshTiersButton.append(icon("refresh"), document.createTextNode(" Refresh"));
  refreshTiersButton.onclick = () => void refreshRegions().then(refreshTiers);
  tierLabelRow.append(tierLabel, refreshTiersButton);
  const tierWrapper = document.createElement("div");
  tierWrapper.className = "choice-list";
  tierWrapper.setAttribute("role", "radiogroup");
  tierWrapper.setAttribute("aria-label", "Price tier");
  const tierLabels = new Map<string, string>();
  const tierStatus = document.createElement("div");
  tierStatus.className = "hint";
  let tierInputs: HTMLInputElement[] = [];
  let whyNot: HTMLElement | null = null;
  // Tiers are region-specific (create.sh checks deploy.conf's
  // DROPLET_REGION), so they're refetched whenever the selected game
  // changes rather than kept static — see refreshTiers()/render() below.
  let tiersLoadedForApp = "";
  let tierCheckToken = 0;
  tierWrap.append(tierLabelRow, tierWrapper, tierStatus);

  const sqlUserField = createSecretField("DEPLOY_SQL_USER", "text", () => void render());
  const sqlPasswordField = createSecretField("DEPLOY_SQL_PASSWORD", "password", () => void render());
  const gpgPassphraseField = createSecretField(
    "GPG_PASSPHRASE (only if restoring a backup)",
    "password",
    () => void render(),
  );

  // Extra secrets named in deploy.conf EXTRA_ENV_VARS — names are not
  // secret and come from config; values are typed here at deploy time.
  // With "Remember on this computer" they live in the OS keyring, not
  // deploy.conf / settings.json.
  const extraEnvWrap = document.createElement("div");
  extraEnvWrap.className = "field-grid";
  extraEnvWrap.style.display = "none";
  const extraEnvFields = new Map<string, SecretField>();

  // One button tests every extra key at once, using whatever value is in each
  // field right now (so the environment-vs-keychain choice made above is what
  // gets tested). Each key shows Pass / Failed / Skipped beside its field —
  // Skipped when no key check is enabled for it in the Config tab.
  const testAllRow = document.createElement("div");
  testAllRow.className = "test-all-row";
  const testAllButton = document.createElement("button");
  testAllButton.type = "button";
  testAllButton.className = "secondary";
  testAllButton.textContent = "Test all keys";
  // Testing keys needs no DigitalOcean access, so this stays clickable even
  // while the rest of the panel is dimmed by a failing prerequisite check.
  testAllButton.style.pointerEvents = "auto";
  const testAllSummary = document.createElement("span");
  testAllSummary.className = "secret-check-result";
  testAllRow.append(testAllButton, testAllSummary);

  function clearTestSummary() {
    testAllSummary.textContent = "";
    testAllSummary.className = "secret-check-result";
  }

  testAllButton.onclick = async () => {
    testAllButton.disabled = true;
    testAllSummary.className = "secret-check-result";
    testAllSummary.textContent = "Testing…";
    const entries = [...extraEnvFields];
    const results = await Promise.all(entries.map(([, field]) => field.runCheck()));

    let pass = 0;
    let failed = 0;
    let unverified = 0;
    let skipped = 0;
    for (const [i, [, field]] of entries.entries()) {
      const result = results[i];
      if (result === null) {
        skipped++;
        field.showSkipped(field.hasChecker() ? "the field is empty." : "no key check is enabled for it in the Config tab.");
      } else if (result.status === "ok") {
        pass++;
      } else if (result.status === "invalid") {
        failed++;
      } else {
        unverified++;
      }
    }

    const parts = [`${pass} pass`, `${failed} failed`];
    if (unverified > 0) parts.push(`${unverified} couldn't verify`);
    parts.push(`${skipped} skipped`);
    testAllSummary.textContent = parts.join(" · ");
    testAllSummary.className = `secret-check-result ${failed > 0 ? "fail" : pass > 0 && unverified === 0 ? "ok" : ""}`.trim();
    testAllButton.disabled = false;
  };

  let extraEnvFor = "";
  // What the fields' "Test key" buttons were last attached for. Checks are
  // editable in the Config tab, so saving there must update these without
  // rebuilding the fields (which would wipe a key the operator just typed).
  let extraEnvChecksFor = "";

  function extraEnvNames(): string[] {
    return resolveExtraEnvNames(
      state.deployConf?.extraEnvVars ?? "",
      state.deployConf?.envVarPrefix ?? "",
    );
  }

  function rebuildExtraEnvFields() {
    const names = extraEnvNames();
    const key = `${state.appName}\0${names.join(" ")}`;
    const checksKey = JSON.stringify(state.deployConf?.secretChecks ?? []);
    if (key === extraEnvFor) {
      if (checksKey !== extraEnvChecksFor) {
        extraEnvChecksFor = checksKey;
        void attachChecks(key, names);
      }
      return;
    }
    extraEnvFor = key;
    extraEnvChecksFor = checksKey;
    extraEnvWrap.innerHTML = "";
    extraEnvFields.clear();
    extraEnvWrap.style.display = names.length ? "" : "none";
    clearTestSummary();
    for (const name of names) {
      // Editing a key (or switching its source) makes the last summary stale.
      const field = createSecretField(
        name,
        "password",
        () => {
          clearTestSummary();
          void render();
        },
        clearTestSummary,
      );
      extraEnvWrap.appendChild(field.wrap);
      extraEnvFields.set(name, field);
    }
    void fillSecrets();
    void attachChecks(key, names);
  }

  // Offers "Test key" only for secrets whose deploy.conf has a SECRET_CHECK_*
  // line. forKey stamps the lookup with the field set it was started for, so
  // a slow answer can't attach buttons to another game's fields after a switch.
  async function attachChecks(forKey: string, names: string[]) {
    const { opsDir, appName } = state;
    if (!opsDir || !appName || names.length === 0) return;
    try {
      const configured = new Set((await configuredSecretChecks(opsDir, appName, names)) ?? []);
      if (extraEnvFor !== forKey) return;
      for (const [name, field] of extraEnvFields) {
        // No per-field button: "Test all keys" above the fields runs them all.
        field.setChecker(configured.has(name) ? (value) => checkExtraSecret(opsDir, appName, name, value) : null, false);
      }
    } catch (err) {
      // Untested keys are still deployable, but say so — silently showing no
      // buttons is indistinguishable from "no checks configured".
      if (extraEnvFor === forKey) {
        checkStatus.textContent = `Couldn't load key checks: ${err instanceof Error ? err.message : String(err)}`;
      }
    }
  }

  // Fingerprints of key values the operator was told were rejected and chose
  // to deploy with anyway (by clicking Deploy a second time). Hashed rather
  // than stored so a rejected key doesn't linger in memory beside its field.
  const acknowledgedBadKeys = new Set<string>();

  async function fingerprint(name: string, value: string): Promise<string> {
    const data = new TextEncoder().encode(`${name}\0${value}`);
    const digest = await crypto.subtle.digest("SHA-256", data);
    return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
  }

  const checkStatus = document.createElement("div");
  checkStatus.className = "status-line";

  // Tests every extra key that has a configured check, before anything is
  // saved or created. Only a key the service actively rejects stops the
  // deploy, and only once: the operator can click Deploy again to override
  // (the check itself could be misconfigured). "Couldn't verify" never blocks.
  async function keysOkToDeploy(): Promise<boolean> {
    checkStatus.textContent = "";
    const entries = [...extraEnvFields];
    if (entries.length === 0) return true;
    deployButton.disabled = true;
    const results = await Promise.all(entries.map(([, field]) => field.runCheck()));

    const rejected: [string, string][] = [];
    const unverified: string[] = [];
    for (const [i, [name, field]] of entries.entries()) {
      const status = results[i]?.status;
      if (status === "unverified") unverified.push(name);
      if (status !== "invalid") continue;
      const print = await fingerprint(name, field.input.value);
      if (!acknowledgedBadKeys.has(print)) rejected.push([name, print]);
    }

    if (rejected.length > 0) {
      for (const [, print] of rejected) acknowledgedBadKeys.add(print);
      const many = rejected.length > 1;
      checkStatus.textContent = `Deploy not started — ${rejected.map(([n]) => n).join(", ")} ${many ? "were" : "was"} rejected (see above). Fix the key${many ? "s" : ""}, or click Deploy again to deploy anyway.`;
      void render();
      return false;
    }
    acknowledgedBadKeys.clear();
    if (unverified.length > 0) {
      checkStatus.textContent = `Couldn't verify ${unverified.join(", ")} (see above) — deploying anyway.`;
    }
    return true;
  }

  async function fillSecrets() {
    try {
      const { env, keyring } = await loadSecrets(extraEnvNames());
      sqlUserField.applyLoaded(env.sqlUser ?? "", keyring.sqlUser ?? "");
      sqlPasswordField.applyLoaded(env.sqlPassword ?? "", keyring.sqlPassword ?? "");
      gpgPassphraseField.applyLoaded(env.gpgPassphrase ?? "", keyring.gpgPassphrase ?? "");
      const envByKey = new Map((env.extraEnv ?? []).map((ev) => [ev.key, ev.value]));
      const keyringByKey = new Map((keyring.extraEnv ?? []).map((ev) => [ev.key, ev.value]));
      for (const [name, field] of extraEnvFields) {
        field.applyLoaded(envByKey.get(name) ?? "", keyringByKey.get(name) ?? "");
      }
      void render();
    } catch {
      // Shouldn't happen — LoadSecrets falls back to env if the keyring is
      // unavailable. Leave fields empty so the operator can still type.
    }
  }

  const backupWarning = document.createElement("div");
  backupWarning.className = "status-line";

  const rememberWrap = document.createElement("div");
  rememberWrap.className = "field desktop-only"; // there is no keychain on the web server
  const rememberLabel = document.createElement("label");
  rememberLabel.className = "switch";
  const rememberCheck = document.createElement("input");
  rememberCheck.type = "checkbox";
  rememberCheck.setAttribute("role", "switch");
  rememberLabel.append(rememberCheck, make("span", "switch-track"), make("span", "switch-text", "Remember secrets on this computer"));
  const rememberHint = document.createElement("p");
  rememberHint.className = "hint";
  rememberHint.textContent =
    "Saved in the OS keychain when you deploy — never in the repo or deploy.conf. Empty fields are filled from environment variables (WSL included) or the keychain; where both hold different values, pick one.";
  const rememberStatus = document.createElement("div");
  rememberStatus.className = "status-line";
  const forgetButton = document.createElement("button");
  forgetButton.type = "button";
  forgetButton.className = "link-button danger desktop-only";
  forgetButton.textContent = "Forget saved secrets";
  rememberWrap.className = "field remember-box desktop-only";
  rememberWrap.append(rememberLabel, rememberHint, rememberStatus);

  void loadSettings().then((s) => {
    rememberCheck.checked = Boolean(s.rememberSecrets);
  });
  rememberCheck.onchange = () => {
    void setRememberSecrets(rememberCheck.checked).catch((err) => {
      rememberStatus.textContent = `Couldn't save preference: ${err instanceof Error ? err.message : String(err)}`;
    });
    sqlUserField.refreshTypedHint(rememberCheck.checked);
    sqlPasswordField.refreshTypedHint(rememberCheck.checked);
    gpgPassphraseField.refreshTypedHint(rememberCheck.checked);
    for (const field of extraEnvFields.values()) field.refreshTypedHint(rememberCheck.checked);
  };
  forgetButton.onclick = async () => {
    rememberStatus.textContent = "";
    try {
      await forgetSecrets(extraEnvNames());
      sqlUserField.reset();
      sqlPasswordField.reset();
      gpgPassphraseField.reset();
      for (const field of extraEnvFields.values()) field.reset();
      rememberStatus.textContent = "Saved secrets removed from the OS keychain.";
      void render();
    } catch (err) {
      rememberStatus.textContent = `Couldn't forget secrets: ${err instanceof Error ? err.message : String(err)}`;
    }
  };

  const openBackupsButton = document.createElement("button");
  openBackupsButton.type = "button";
  openBackupsButton.className = "secondary desktop-only"; // opens a folder on the machine the app runs on
  openBackupsButton.textContent = "Open backups folder";
  // Stays clickable even while the rest of the panel is disabled (e.g.
  // preflight failing) — it's just inspecting files, not deploying.
  openBackupsButton.style.pointerEvents = "auto";
  openBackupsButton.onclick = () => void openBackupsFolder(state.opsDir, state.appName);

  const deployButton = document.createElement("button");
  deployButton.className = "primary-action";
  deployButton.append(icon("rocket"), document.createTextNode("Deploy"));

  // create.sh can run for several games at once (see scriptrunner.go) — this
  // pane just re-points at whichever game is currently selected; a game
  // deploying in the background keeps streaming into its own buffered
  // history even while a different game is on screen.
  const logPane = createLogPane("create", (info) => {
    // deployButton's own enabled state is recomputed in render() below —
    // fields were cleared when the run started, so formFilled() correctly
    // keeps it disabled until the operator refills them for another attempt.
    // Only touch global status if this finish is for the game currently on
    // screen — a background game's status gets rechecked fresh whenever the
    // operator selects it (see appPanel.ts's chooseApp).
    const adopted = pendingTarget.get(info.appName);
    pendingTarget.delete(info.appName);
    if (info.appName !== state.appName && !(info.code === 0 && adopted)) return;
    void (async () => {
      let adoptError = "";
      if (info.code === 0 && adopted) adoptError = await adoptTarget(info.appName, adopted);
      if (info.appName !== state.appName) {
        notify();
        return;
      }
      if (adoptError) {
        checkStatus.textContent = `Deployed, but couldn't switch TARGET in deploy.conf (${adoptError}). Set it in Config so status, Redeploy and Tear down look in the right place.`;
      }
      // On success we already know the outcome — create.sh just finished
      // creating the droplet + app — so set status directly rather than
      // re-querying doctl immediately after, which can still report the old
      // state for a few seconds (DO API eventual consistency). Only a
      // failure (partial/unknown state) needs a real re-check.
      if (info.code === 0) {
        // Re-query to pick up the new app's ingress URL, but keep the
        // deployed flags forced on: doctl can still report the old state for
        // a few seconds (DO API eventual consistency), and we already know
        // create.sh just finished successfully.
        await refreshStatus();
        state.status = {
          dropletExists: true,
          appExists: true,
          holocron: state.status?.holocron ?? isHolocronGame(),
          funnelOn: state.status?.funnelOn ?? false,
          appURL: state.status?.appURL ?? "",
          // A fresh deploy starts the clock now; the reconcile a few seconds
          // later replaces this with Digital Ocean's own creation time.
          upSince: state.status?.upSince || new Date().toISOString(),
        };
        // Whatever teardown history existed for this game was for a
        // deployment that no longer exists — a successful deploy makes it
        // stale, and leaving it in place is what made switching to
        // Teardown right after deploying show an unrelated old run.
        clearGameRun("delete", info.appName);
      } else {
        await refreshStatus();
      }
      void render();
      notify();
      // Also picks up the app's ingress URL if DO hadn't assigned one yet
      // when the status above was read.
      scheduleStatusReconcile(info.appName);
    })();
  });

  deployButton.onclick = async () => {
    if (!state.appName || !state.opsDir) return;
    const appName = state.appName;
    const tier = tierInputs.find((i) => i.checked)?.value ?? "";
    const target = targetOverride();
    const sshKeyName = sshKeySelect.value;
    const sqlUser = sqlUserField.input.value;
    const sqlPassword = sqlPasswordField.input.value;
    const gpgPassphrase = gpgPassphraseField.input.value;
    const extraEnv: ExtraEnvVar[] = [];
    for (const [name, field] of extraEnvFields) {
      extraEnv.push({ key: name, value: field.input.value });
    }

    if (!(await keysOkToDeploy())) return;

    if (rememberCheck.checked) {
      try {
        await saveSecrets({
          sqlUser,
          sqlPassword,
          gpgPassphrase,
          extraEnv,
        });
        rememberStatus.textContent = "";
      } catch (err) {
        rememberStatus.textContent = `Couldn't save to the OS keychain: ${err instanceof Error ? err.message : String(err)}`;
      }
    }

    let restoring = "unknown";
    try {
      restoring = (await hasBackups(state.opsDir, appName)) ? "yes — latest backup" : "no backups found";
    } catch {
      // Informational only; leave it as "unknown".
    }

    // Mark this game as running immediately (before the first log line
    // arrives) so the button/tab reflect it right away, and record the
    // non-secret settings it's running with for the progress view.
    clearGameRun("create", appName);
    // A new deploy makes the last teardown's output irrelevant. Clearing it
    // here, rather than only when the deploy finishes (below), means it can't
    // linger under the new deploy's log just because the operator had another
    // game selected when it finished. A failed deploy still keeps its own log.
    clearGameRun("delete", appName);
    const run = getGameRun("create", appName);
    run.running = true;
    // Everything the run was launched with: the deploy.conf values, the
    // choices made on this tab, and whether each secret was filled in (never
    // its value) — so a run in progress shows exactly what it's running with.
    const conf = state.deployConf;
    const setMark = (value: string) => (value ? "✓ set" : "✗ not set");
    const holocron = deployHolocron();
    const doOnly = <T>(rows: T[]): T[] => (holocron ? [] : rows);
    run.params = [
      ["App name", conf?.appName || appName],
      ["Runs on", `${holocron ? "home server (holocron)" : "Digital Ocean"}${target ? " (deploy.conf TARGET is switched to it once the deploy succeeds)" : ""}`],
      ["Git repo", conf?.gitRepo || "—"],
      ["Git branch", conf?.gitBranch || "repo default"],
      ...(conf?.gitUpstream ? [["Upstream", conf.gitUpstream] as [string, string]] : []),
      ["Env var prefix", conf?.envVarPrefix || "—"],
      ["Database", conf?.dbName || "—"],
      ["HTTP port", conf?.httpPort || "—"],
      ...(holocron ? [["Host port", conf?.holocronHostPort || "—"] as [string, string]] : []),
      ...doOnly([
        ["Droplet image", conf?.dropletImage || "default"] as [string, string],
        ["SSH key", sshKeyName] as [string, string],
        ["Region", regionSelect.value] as [string, string],
        ["Price tier", tierLabels.get(tier) ?? tier] as [string, string],
      ]),
      ["Restore backup", restoring],
      ...doOnly([
        ["DEPLOY_SQL_USER", setMark(sqlUser)] as [string, string],
        ["DEPLOY_SQL_PASSWORD", setMark(sqlPassword)] as [string, string],
      ]),
      ["GPG_PASSPHRASE", setMark(gpgPassphrase)],
      ...extraEnv.map(({ key, value }) => [key, setMark(value)] as [string, string]),
    ];
    deployButton.disabled = true;

    // Drop secrets from the DOM unless they were just written to the OS
    // keychain — then they stay filled so a retry doesn't require retyping.
    if (!rememberCheck.checked) {
      sqlUserField.reset();
      sqlPasswordField.reset();
      gpgPassphraseField.reset();
      for (const field of extraEnvFields.values()) field.reset();
    }
    notify();

    if (target) pendingTarget.set(appName, target);
    else pendingTarget.delete(appName);
    await runCreate({
      opsDir: state.opsDir,
      appName,
      sshKeyName,
      tier,
      region: regionSelect.value,
      target,
      autoYes: true,
      sqlUser,
      sqlPassword,
      gpgPassphrase,
      extraEnv,
    }, run.params ?? []);
  };

  const credsGrid = document.createElement("div");
  credsGrid.className = "field-grid";
  credsGrid.append(sqlUserField.wrap, sqlPasswordField.wrap, gpgPassphraseField.wrap);

  const bar = actionBar();
  bar.status.append(targetStatusMirror(), backupWarning, checkStatus);
  bar.buttons.append(openBackupsButton, deployButton);
  const actionRow = bar.el;

  // Why Deploy is greyed out, when nothing else on screen says so.
  function targetStatusMirror(): HTMLElement {
    const hint = make("div", "status-line deploy-why");
    whyNot = hint;
    return hint;
  }

  // Shown instead of the form once a failed deploy has been torn down — see
  // the "resolved" case in render() below. Clearing the run here is an
  // explicit operator action (as opposed to teardownPanel.ts clearing it
  // automatically), so the failure stays visible — summary, params, and
  // log — until the operator has actually looked at it and is ready to
  // fill in a fresh attempt.
  const startNewRow = document.createElement("div");
  startNewRow.className = "row start-new";
  const startNewButton = document.createElement("button");
  startNewButton.type = "button";
  startNewButton.className = "secondary";
  startNewButton.textContent = "Start New Deploy";
  startNewButton.onclick = () => {
    clearGameRun("create", state.appName);
    notify();
  };
  startNewRow.append(startNewButton);

  const runSummary = createRunSummary("create");

  // Everything the operator fills in — hidden while a run is in flight, so
  // switching back to a deploying game shows its progress rather than an
  // inert form implying it hasn't started.
  const whereSection = section("Destination");
  const dropletGrid = make("div", "field-grid");
  dropletGrid.append(regionWrap, sshKeyWrap);
  whereSection.body.append(targetWrap, dropletGrid, tierWrap);
  const credsSection = section("Credentials", "Used for this run only, unless you choose to remember them.");
  credsSection.actions.append(forgetButton);
  credsSection.body.append(credsGrid, rememberWrap);
  const keysSection = section("App secrets", "The EXTRA_ENV_VARS from Config, handed to the game.");
  keysSection.actions.append(testAllRow);
  keysSection.body.append(extraEnvWrap);
  extraEnvWrap.className = "field-grid";

  const formParts = [introHint, whereSection.el, credsSection.el, keysSection.el, actionRow];

  el.append(introHint, whereSection.el, credsSection.el, keysSection.el, actionRow, startNewRow, runSummary.el, logPane.el);

  async function refreshKeys() {
    if (!state.opsDir) return;
    const previously = sshKeySelect.value;
    sshKeySelect.innerHTML = "";
    try {
      const keys = (await listSSHKeys(state.opsDir)) ?? [];
      for (const key of keys) {
        const opt = document.createElement("option");
        opt.value = key;
        opt.textContent = key;
        sshKeySelect.appendChild(opt);
      }
      if (previously && keys.includes(previously)) {
        sshKeySelect.value = previously;
      }
      sshKeyHint.textContent =
        keys.length > 0
          ? "Only keys that exist both on this DigitalOcean account and on this computer (~/.ssh or ssh-agent)."
          : "None of this account's SSH keys are on this computer. Add this PC's public key to DigitalOcean, or copy the matching private key into ~/.ssh.";
    } catch (err) {
      sshKeyHint.textContent = `Could not list SSH keys: ${err instanceof Error ? err.message : String(err)}`;
    }
    void render();
  }

  // Populates regionSelect with the regions create.sh reports as offering
  // at least one tier, preselecting deploy.conf's DROPLET_REGION (or the
  // nyc3 default) when it's among them.
  async function refreshRegions() {
    if (!state.opsDir || !state.appName) return;
    const configured = state.deployConf?.dropletRegion?.trim() || "nyc3";
    regionStatus.textContent = "Loading regions…";

    let regions: RegionOption[] = [];
    try {
      regions = (await listAvailableRegions(state.opsDir, state.appName)) ?? [];
    } catch (err) {
      // Clear both lists: an unknown region set means the tiers currently
      // on screen (if any) describe a region we can no longer vouch for.
      regionSelect.innerHTML = "";
      clearTiers();
      tierStatus.textContent = "";
      regionStatus.textContent = `Could not load regions: ${err instanceof Error ? err.message : String(err)}`;
      return;
    }

    regionSelect.innerHTML = "";

    // The configured region is always the selected one, even when it offers
    // nothing — silently deploying somewhere the operator didn't choose is
    // a real change (latency, cost, data residency), and pairing that with
    // a populated tier list reads as "the configured region has tiers". It
    // gets listed as an explicitly unavailable option instead, so the empty
    // tier list below is clearly about the region on screen.
    const configuredIsAvailable = regions.some((r) => r.slug === configured);
    if (!configuredIsAvailable) {
      const opt = document.createElement("option");
      opt.value = configured;
      opt.textContent = `${configured} — no matching tiers`;
      regionSelect.appendChild(opt);
    }
    for (const region of regions) {
      const opt = document.createElement("option");
      opt.value = region.slug;
      opt.textContent = `${region.slug} — ${region.name}`;
      regionSelect.appendChild(opt);
    }

    regionSelect.value = configured;
    renderRegionMarker();
    if (configuredIsAvailable) {
      regionStatus.textContent = "";
    } else if (regions.length > 0) {
      regionStatus.textContent = `${configured} (from deploy.conf) doesn't sell these droplet sizes. Pick another region to deploy there this time, or change DROPLET_REGION in Config.`;
    } else {
      clearTiers();
      tierStatus.textContent = "";
      regionStatus.textContent = "No regions offering these tiers were found.";
    }
  }

  function clearTiers() {
    tierWrapper.innerHTML = "";
    tierInputs = [];
  }

  // Populates tierWrapper with a radio button per tier create.sh's
  // --list-tiers reports as available in the selected region. Preserves the
  // previously-checked tier across a refresh when it's still on offer, so
  // re-checking availability doesn't silently clear the operator's choice.
  async function refreshTiers() {
    if (!state.opsDir || !state.appName) return;
    tiersLoadedForApp = state.appName;
    const previouslyChecked = tierInputs.find((i) => i.checked)?.value;
    refreshTiersButton.disabled = true;
    // Each check is stamped so a slow one that resolves after the operator
    // has already switched region (or game) can't repopulate the radios
    // with tiers for the region they moved away from.
    const token = ++tierCheckToken;
    const checkedRegion = regionSelect.value;
    clearTiers();
    tierStatus.textContent = "Checking tier availability…";

    let tiers: TierOption[] = [];
    try {
      tiers = (await listAvailableTiers(state.opsDir, state.appName, checkedRegion)) ?? [];
    } catch (err) {
      if (token !== tierCheckToken) return;
      clearTiers();
      tierStatus.textContent = `Could not check tier availability: ${err instanceof Error ? err.message : String(err)}`;
      refreshTiersButton.disabled = false;
      void render();
      return;
    }
    if (token !== tierCheckToken) return;

    clearTiers();
    for (const tier of tiers) {
      const option = choice("tier", String(tier.number), `Tier ${tier.number}`, tier.label);
      option.input.checked = String(tier.number) === previouslyChecked;
      option.input.onchange = () => void render();
      tierInputs.push(option.input);
      tierLabels.set(String(tier.number), `${tier.number}) ${tier.label}`);
      tierWrapper.appendChild(option.el);
    }
    const region = regionSelect.value || state.deployConf?.dropletRegion?.trim() || "nyc3 (default)";
    tierStatus.textContent =
      tiers.length > 0 ? "" : `No price tiers are available in region ${region} — pick another region above.`;
    refreshTiersButton.disabled = false;
    void render();
  }

  function formFilled(): boolean {
    // A home-server game needs no droplet tier, DigitalOcean ssh key or database
    // user (the box makes its own database password): only the extra keys.
    if (deployHolocron()) {
      for (const field of extraEnvFields.values()) {
        if (field.input.value.trim() === "") return false;
      }
      return true;
    }
    const tierChosen = tierInputs.some((i) => i.checked);
    if (
      !tierChosen ||
      !sshKeySelect.value ||
      sqlUserField.input.value.trim() === "" ||
      sqlPasswordField.input.value.trim() === ""
    ) {
      return false;
    }
    for (const field of extraEnvFields.values()) {
      if (field.input.value.trim() === "") return false;
    }
    return true;
  }

  async function render() {
    // A create run in flight wins over Digital Ocean's status: mid-deploy
    // the droplet exists before the app does, so status alone reads as
    // "deployed" and this panel would hand over to Teardown partway through
    // its own run.
    const running = isGameRunning("create", state.appName);
    const deleting = isGameRunning("delete", state.appName);
    // The redeploy panel owns the Action tab while one is in flight — without
    // this, a game with a leftover create log would show that old log above it.
    const redeploying = isGameRunning("redeploy", state.appName);
    const deployed = isDeployed() === true;
    const failedCreate = hasFailedExit("create", state.appName);
    // Keep this panel (and its log) visible after a create finishes —
    // otherwise isDeployed() hides the log and swaps to empty Teardown.
    const show =
      Boolean(state.appName) &&
      !deleting &&
      !redeploying &&
      (running || failedCreate || hasCreateLog(state.appName) || !deployed);
    el.style.display = show ? "" : "none";
    if (!show) return;

    syncTarget();
    const holocron = deployHolocron();
    introHint.textContent = holocron
      ? "Builds the game on the home server and starts it, restoring the latest backup if there is one. It stays private until you turn on Funnel."
      : "Creates a database droplet and an App Platform app for this game, restoring the latest backup.";
    whereSection.desc.textContent = holocron ? "Runs in Docker on the home server, next to its shared database." : "A droplet for the database and an App Platform app for the game.";
    logPane.showGame(state.appName);
    runSummary.render(state.appName, { running: "Deploying", done: "Deployed" });
    rebuildExtraEnvFields();
    // A failed create whose cloud resources have since been torn down
    // (teardownPanel.ts keeps this record instead of clearing it — see its
    // comment) is its own state: distinct from a failed create that still
    // has a droplet sitting around (form stays usable there, unchanged), and
    // from a fresh/never-run game (form should just show). Here the operator
    // has already cleaned up; showing the fillable form back immediately
    // reads as "nothing happened" and invites hitting Deploy again without
    // ever having seen why it failed. Start New Deploy is the one way out.
    const resolved = failedCreate && !deployed;
    const hideForm = running || (deployed && !failedCreate) || resolved;
    for (const part of formParts) part.style.display = hideForm ? "none" : "";
    if (!hideForm && extraEnvFields.size === 0) keysSection.el.style.display = "none";
    // The droplet/DigitalOcean fields don't apply to a home-server game.
    if (!hideForm && holocron) {
      sshKeyWrap.style.display = "none";
      regionWrap.style.display = "none";
      tierWrap.style.display = "none";
    }
    sqlUserField.wrap.style.display = holocron ? "none" : "";
    sqlPasswordField.wrap.style.display = holocron ? "none" : "";
    startNewRow.style.display = resolved ? "" : "none";

    // Skip the availability checks entirely while the form is hidden — a
    // run in flight, or a finished create whose log we're still showing.
    if (!hideForm && !holocron && state.appName !== tiersLoadedForApp) {
      tiersLoadedForApp = state.appName;
      void refreshRegions().then(refreshTiers);
    }
    if (!hideForm && !holocron && state.opsDir && keysLoadedForOpsDir !== state.opsDir) {
      keysLoadedForOpsDir = state.opsDir;
      void refreshKeys();
    }
    const ready = Boolean(state.deployConfFound && state.opsDir && preflightPassed());
    // Dims the whole panel (including the log) when the form is shown but
    // not fillable yet — e.g. preflight failing. Not applied while the form
    // is hidden: there's no reason to grey out the log the operator is
    // watching just because the (hidden) form beneath it isn't ready.
    el.dataset.disabled = !hideForm && !ready ? "true" : "false";
    const targetBlocked = hideForm ? "" : renderTarget();
    deployButton.disabled = !ready || running || !formFilled() || targetBlocked !== "";
    if (whyNot) {
      whyNot.textContent =
        !hideForm && ready && !running && targetBlocked === "" && !formFilled()
          ? holocron
            ? "Fill in every app secret to deploy."
            : "Choose a price tier and SSH key, and fill in the SQL user, password and app secrets to deploy."
          : "";
    }

    if (hideForm) return;
    if (!state.deployConfFound) {
      backupWarning.textContent = "Fill in the Config tab before deploying.";
    } else if (!preflightPassed()) {
      backupWarning.textContent = "Blocked by a failing prerequisite check (see the banner above).";
    } else {
      const ok = await hasBackups(state.opsDir, state.appName);
      backupWarning.textContent = ok
        ? ""
        : holocron
          ? "No backup found — the game starts with a fresh, empty database."
          : "No backup found (backups/*.gpg) — the game starts with a fresh, empty database.";
    }
  }

  void render();
  return { el, render: () => void render() };
}
