import {
  createDeployConf,
  loadDeployConf,
  loadSecrets,
  saveDeployConf,
  testSecretCheck,
  type DeployConf,
  type SecretCheckEntry,
} from "./api";
import { parseExtraEnvVars, serializeExtraEnvVars, resolveExtraEnvName, type ExtraEnvEntry } from "./extraEnv";
import { createSecretField } from "./secretField";
import { joinSpec, specHost, splitSpec } from "./secretCheckSpec";
import { refreshGames } from "./appPanel";
import { state, notify, isGameRunning } from "./state";

// True while either script is running for the selected game — deploy.conf
// changing mid-run wouldn't affect that run (create.sh/delete.sh already
// have their own copy of the values), but it would be misleading: the
// operator could edit DB_NAME or GIT_REPO believing it applies to the run
// in progress, when it only takes effect on the next one.
function configLocked(): boolean {
  return isGameRunning("create", state.appName) || isGameRunning("delete", state.appName);
}

const emptyConf: DeployConf = {
  appName: "",
  envVarPrefix: "",
  dbName: "",
  httpPort: "",
  gitRepo: "",
  gitUpstream: "",
  gitBranch: "",
  target: "",
  holocronHostPort: "",
  holocronFunnelPort: "",
  holocronBind: "",
  holocronCpus: "",
  holocronMemory: "",
  dropletRegion: "",
  dropletImage: "",
  dropletSize: "",
  extraEnvVars: "",
  maxUptimeHours: "",
  secretChecks: [],
};

// The DeployConf fields edited as plain text inputs (everything but the
// secretChecks list, which lives in the extra-env rows).
type TextFieldKey = Exclude<keyof DeployConf, "secretChecks">;

// Which target a field belongs to: "do" fields only matter for DigitalOcean
// games, "holocron" fields only for games on the home server, the rest for both.
type FieldGroup = "do" | "holocron" | undefined;

const fieldDefs: Array<{ key: TextFieldKey; label: string; required: boolean; group?: FieldGroup }> = [
  { key: "appName", label: "APP_NAME", required: true },
  { key: "envVarPrefix", label: "ENV_VAR_PREFIX", required: true },
  { key: "dbName", label: "DB_NAME", required: true },
  { key: "httpPort", label: "HTTP_PORT", required: true },
  { key: "gitRepo", label: "GIT_REPO (owner/name)", required: true },
  { key: "gitUpstream", label: "GIT_UPSTREAM (optional)", required: false },
  { key: "gitBranch", label: "GIT_BRANCH (blank = repo default)", required: false },
  { key: "holocronHostPort", label: "HOLOCRON_HOST_PORT (port on the home server, one per game)", required: false, group: "holocron" },
  {
    key: "holocronFunnelPort",
    label: "HOLOCRON_FUNNEL_PORT (443, 8443 or 10000 — only needed for Funnel)",
    required: false,
    group: "holocron",
  },
  {
    key: "holocronBind",
    label: "HOLOCRON_BIND (blank = only on the box; 0.0.0.0 = also on your home network)",
    required: false,
    group: "holocron",
  },
  { key: "holocronCpus", label: "HOLOCRON_CPUS (optional, default 1)", required: false, group: "holocron" },
  { key: "holocronMemory", label: "HOLOCRON_MEMORY (optional, default 512m)", required: false, group: "holocron" },
  { key: "dropletRegion", label: "DROPLET_REGION (optional)", required: false, group: "do" },
  { key: "dropletImage", label: "DROPLET_IMAGE (optional)", required: false, group: "do" },
  { key: "dropletSize", label: "DROPLET_SIZE (optional)", required: false, group: "do" },
  { key: "maxUptimeHours", label: "MAX_UPTIME_HOURS (optional — warn when up longer)", required: false },
];

export function createConfigForm(): { el: HTMLElement; render: () => void } {
  const el = document.createElement("div");
  el.innerHTML = `<p class="hint">Stored at games/APP_NAME/deploy.conf. Save it to unlock the Deploy tab.</p>`;

  // Only shown while creating a brand new game (state.deployConfFound ===
  // false) — lets the operator start from an existing game's config instead
  // of typing every field by hand, e.g. for a second instance of the same
  // game (see CLAUDE.md: multiple games/ entries can share GIT_REPO with
  // distinct APP_NAME/DB_NAME). Outside the <form> and explicitly
  // type="button" so it can't be triggered by Enter/submit.
  const cloneWrap = document.createElement("div");
  cloneWrap.className = "field";
  const cloneLabel = document.createElement("label");
  cloneLabel.textContent = "Clone config from";
  const cloneRow = document.createElement("div");
  cloneRow.className = "row";
  const cloneSelect = document.createElement("select");
  const cloneButton = document.createElement("button");
  cloneButton.type = "button";
  cloneButton.className = "secondary";
  cloneButton.textContent = "Clone";
  cloneRow.append(cloneSelect, cloneButton);
  const cloneMessage = document.createElement("div");
  cloneMessage.className = "status-line";
  cloneWrap.append(cloneLabel, cloneRow, cloneMessage);

  const form = document.createElement("form");

  // Where the game runs. Decides which of the fields below apply (droplet
  // settings for DigitalOcean, ports for the home server).
  const targetWrap = document.createElement("div");
  targetWrap.className = "field";
  const targetLabel = document.createElement("label");
  targetLabel.textContent = "TARGET (where the game runs)";
  const targetSelect = document.createElement("select");
  for (const [value, text] of [
    ["", "Digital Ocean (app + database droplet)"],
    ["holocron", "Home server (holocron: Docker, optional Tailscale Funnel)"],
  ]) {
    const opt = document.createElement("option");
    opt.value = value;
    opt.textContent = text;
    targetSelect.appendChild(opt);
  }
  targetWrap.append(targetLabel, targetSelect);
  form.appendChild(targetWrap);

  const grid = document.createElement("div");
  grid.className = "field-grid";
  form.appendChild(grid);
  const inputs: Partial<Record<TextFieldKey, HTMLInputElement>> = {};
  const wrappers: Partial<Record<TextFieldKey, HTMLElement>> = {};

  for (const def of fieldDefs) {
    const wrapper = document.createElement("div");
    wrapper.className = "field";
    const label = document.createElement("label");
    label.textContent = def.label;
    const input = document.createElement("input");
    input.required = def.required;
    wrapper.appendChild(label);
    wrapper.appendChild(input);
    grid.appendChild(wrapper);
    inputs[def.key] = input;
    wrappers[def.key] = wrapper;
  }

  // Hides the droplet fields for a home-server game; the hidden ones keep
  // their values (they are still saved as typed). The home-server fields stay
  // visible for a Digital Ocean game too: the Deploy tab can deploy any game to
  // the home server for one run, and when HOLOCRON_HOST_PORT isn't set it sends
  // you here to set it — it can't be hidden from you then. They are only
  // required (HOST_PORT) once TARGET is the home server.
  function applyTarget() {
    const holocron = targetSelect.value === "holocron";
    for (const def of fieldDefs) {
      const wrapper = wrappers[def.key];
      if (wrapper && def.group === "do") wrapper.style.display = holocron ? "none" : "";
    }
    if (inputs.holocronHostPort) inputs.holocronHostPort.required = holocron;
  }
  targetSelect.onchange = () => applyTarget();
  if (inputs.envVarPrefix) {
    inputs.envVarPrefix.oninput = () => {
      for (const row of extraEnvRows) updateRowResolved(row);
    };
  }

  // EXTRA_ENV_VARS is a list of rows (name + optional prefix concat), not a
  // single space-separated field — commas in a pasted list used to fail
  // validation as part of the name. Stored back as the same deploy.conf
  // string create.sh sources ("+NAME" means concat with ENV_VAR_PREFIX).
  const extraEnvSection = document.createElement("div");
  extraEnvSection.className = "field extra-env-section";
  const extraEnvLabel = document.createElement("label");
  extraEnvLabel.textContent = "EXTRA_ENV_VARS (optional)";
  const extraEnvHint = document.createElement("p");
  extraEnvHint.className = "hint";
  extraEnvHint.textContent =
    'One name per row. Check concat with prefix to prepend ENV_VAR_PREFIX (e.g. YT_API_KEY → TRACK_TIMELINE_YT_API_KEY). Tick "Enable key check" on a row to have the Deploy tab test that key against its service.';
  const extraEnvList = document.createElement("div");
  extraEnvList.className = "extra-env-list";
  const extraEnvAdd = document.createElement("button");
  extraEnvAdd.type = "button";
  extraEnvAdd.className = "secondary";
  extraEnvAdd.textContent = "+ Add extra var";
  extraEnvSection.append(extraEnvLabel, extraEnvHint, extraEnvList, extraEnvAdd);
  form.appendChild(extraEnvSection);

  type ExtraEnvRow = {
    // Holds the name row and the key-check editor beneath it; this is what
    // gets removed, while `wrap` is just the flex row of name/checkboxes/Remove.
    item: HTMLElement;
    wrap: HTMLElement;
    nameInput: HTMLInputElement;
    prefixCheck: HTMLInputElement;
    resolved: HTMLElement;
    // Whether the Deploy tab should test this key at all.
    enableCheck: HTMLInputElement;
    checkUrl: HTMLInputElement;
    checkHeaders: HTMLTextAreaElement;
  };
  const extraEnvRows: ExtraEnvRow[] = [];

  function prefixValue(): string {
    return inputs.envVarPrefix?.value.trim() ?? "";
  }

  function updateRowResolved(row: ExtraEnvRow) {
    const resolved = resolveExtraEnvName(
      { name: row.nameInput.value, concatPrefix: row.prefixCheck.checked },
      prefixValue(),
    );
    row.resolved.textContent = resolved && row.prefixCheck.checked ? `→ ${resolved}` : "";
  }

  function addExtraEnvRow(entry?: ExtraEnvEntry, spec = "") {
    const item = document.createElement("div");
    item.className = "extra-env-item";
    const wrap = document.createElement("div");
    wrap.className = "extra-env-row";

    const nameInput = document.createElement("input");
    nameInput.type = "text";
    nameInput.placeholder = "YT_API_KEY";
    nameInput.value = entry?.name ?? "";
    nameInput.autocomplete = "off";

    const checkLabel = document.createElement("label");
    checkLabel.className = "extra-env-check";
    const prefixCheck = document.createElement("input");
    prefixCheck.type = "checkbox";
    // New rows default to concatenating the prefix — that's the usual case
    // (game-prefixed API keys). Unchecked means inject the name as-is.
    prefixCheck.checked = entry?.concatPrefix ?? true;
    checkLabel.append(prefixCheck, document.createTextNode(" concat with prefix"));

    const resolved = document.createElement("span");
    resolved.className = "extra-env-resolved";

    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "secondary";
    remove.textContent = "Remove";

    // --- key check editor -------------------------------------------------
    // Stored as SECRET_CHECK_<name> (see secretCheckSpec.ts). "Enable key
    // check" is what marks a key as one the Deploy tab tests: it's on when a
    // check is already saved for this row, and the editor below only exists
    // while it's on. Saving with it off drops the row's SECRET_CHECK line.
    const parts = splitSpec(spec);
    const enableLabel = document.createElement("label");
    enableLabel.className = "extra-env-check";
    const enableCheck = document.createElement("input");
    enableCheck.type = "checkbox";
    enableCheck.checked = parts.url !== "";
    enableLabel.append(enableCheck, document.createTextNode(" Enable key check"));

    const body = document.createElement("div");
    body.className = "secret-check-config";
    body.hidden = !enableCheck.checked;
    const hostHint = document.createElement("p");
    hostHint.className = "hint";

    const urlField = document.createElement("div");
    urlField.className = "field";
    const urlLabel = document.createElement("label");
    urlLabel.textContent = "Check URL (GET, https only)";
    const checkUrl = document.createElement("input");
    checkUrl.type = "text";
    checkUrl.autocomplete = "off";
    checkUrl.placeholder = "https://api.example.com/v1/models?key={KEY}";
    checkUrl.value = parts.url;
    urlField.append(urlLabel, checkUrl);

    const headersField = document.createElement("div");
    headersField.className = "field";
    const headersLabel = document.createElement("label");
    headersLabel.textContent = "Headers (optional, one per line)";
    const checkHeaders = document.createElement("textarea");
    checkHeaders.rows = 2;
    checkHeaders.spellcheck = false;
    checkHeaders.placeholder = "x-api-key: {KEY}";
    checkHeaders.value = parts.headers;
    headersField.append(headersLabel, checkHeaders);

    const checkHint = document.createElement("p");
    checkHint.className = "hint";
    checkHint.textContent =
      "Put {KEY} where the key goes (in the URL and/or a header). Pick a free, read-only endpoint. A 400/401/403 blocks the deploy; rate limits and network errors only warn. The key is sent to whatever host you enter here.";

    // Tests the unsaved values above, so a check can be tried before saving.
    // Pre-filled from the environment / OS keychain like the Deploy tab's
    // field, but only once the editor is opened, so the keychain isn't read
    // for every game just by viewing its Config tab.
    const testField = createSecretField("Key to test with", "password", () => {});
    // Keys are never typed into the web UI, so a key cannot be tried here.
    testField.wrap.classList.add("desktop-only");
    testField.setChecker(async (value) => {
      const current = joinSpec(checkUrl.value, checkHeaders.value);
      if (!current) return { status: "unverified", detail: "Enter a check URL first.", host: "" };
      return testSecretCheck(current, value);
    });

    let prefilledFor = "";
    async function prefill() {
      const name = resolveExtraEnvName({ name: nameInput.value, concatPrefix: prefixCheck.checked }, prefixValue());
      if (!name || name === prefilledFor) return;
      prefilledFor = name;
      try {
        const { env, keyring } = await loadSecrets([name]);
        testField.applyLoaded(
          env.extraEnv?.find((e) => e.key === name)?.value ?? "",
          keyring.extraEnv?.find((e) => e.key === name)?.value ?? "",
        );
      } catch {
        prefilledFor = "";
      }
    }
    function refreshHostHint() {
      const host = specHost(joinSpec(checkUrl.value, checkHeaders.value));
      hostHint.textContent = host ? `Sends the key to ${host}.` : "";
      hostHint.hidden = !host;
    }
    const onSpecEdit = () => {
      testField.clearCheck();
      refreshHostHint();
    };
    checkUrl.oninput = onSpecEdit;
    checkHeaders.oninput = onSpecEdit;
    refreshHostHint();

    // The values typed into the editor stay in place while the box is
    // unticked, so ticking it again in the same session restores them; they
    // only stop being saved.
    enableCheck.onchange = () => {
      body.hidden = !enableCheck.checked;
      testField.clearCheck();
      if (enableCheck.checked) void prefill();
    };

    body.append(urlField, headersField, hostHint, checkHint, testField.wrap);

    const row: ExtraEnvRow = { item, wrap, nameInput, prefixCheck, resolved, enableCheck, checkUrl, checkHeaders };
    nameInput.oninput = () => updateRowResolved(row);
    prefixCheck.onchange = () => updateRowResolved(row);
    remove.onclick = () => {
      item.remove();
      const idx = extraEnvRows.indexOf(row);
      if (idx >= 0) extraEnvRows.splice(idx, 1);
    };

    wrap.append(nameInput, checkLabel, enableLabel, resolved, remove);
    item.append(wrap, body);
    extraEnvList.appendChild(item);
    extraEnvRows.push(row);
    updateRowResolved(row);
    if (enableCheck.checked) void prefill();
  }

  extraEnvAdd.onclick = () => addExtraEnvRow();

  function extraEnvFromRows(): string {
    return serializeExtraEnvVars(
      extraEnvRows.map((r) => ({
        name: r.nameInput.value,
        concatPrefix: r.prefixCheck.checked,
      })),
    );
  }

  // One SECRET_CHECK_<name> per row with "Enable key check" ticked. A row with
  // it unticked saves no check, which also removes any existing line for it
  // (see deployconf.Save).
  function secretChecksFromRows(): SecretCheckEntry[] {
    const checks: SecretCheckEntry[] = [];
    for (const r of extraEnvRows) {
      const name = r.nameInput.value.trim();
      const spec = joinSpec(r.checkUrl.value, r.checkHeaders.value);
      if (name && r.enableCheck.checked && spec) checks.push({ name, spec });
    }
    return checks;
  }

  // Enabled but no URL would silently save nothing — say so instead.
  function enabledChecksMissingURL(): string[] {
    return extraEnvRows
      .filter((r) => r.enableCheck.checked && !r.checkUrl.value.trim())
      .map((r) => r.nameInput.value.trim() || "(unnamed)");
  }

  function fillExtraEnvRows(raw: string, checks: SecretCheckEntry[]) {
    extraEnvList.innerHTML = "";
    extraEnvRows.length = 0;
    for (const entry of parseExtraEnvVars(raw)) {
      addExtraEnvRow(entry, checks.find((c) => c.name === entry.name)?.spec ?? "");
    }
  }

  const saveButton = document.createElement("button");
  saveButton.type = "button";
  form.appendChild(saveButton);

  const message = document.createElement("div");
  message.className = "status-line";
  el.appendChild(cloneWrap);
  el.appendChild(form);
  el.appendChild(message);

  function currentConf(): DeployConf {
    const conf = { ...emptyConf };
    for (const def of fieldDefs) {
      conf[def.key] = inputs[def.key]!.value;
    }
    conf.target = targetSelect.value;
    conf.extraEnvVars = extraEnvFromRows();
    conf.secretChecks = secretChecksFromRows();
    return conf;
  }

  function fillForm(conf: DeployConf) {
    for (const def of fieldDefs) {
      inputs[def.key]!.value = conf[def.key] ?? "";
    }
    targetSelect.value = conf.target === "holocron" ? "holocron" : "";
    applyTarget();
    fillExtraEnvRows(conf.extraEnvVars ?? "", conf.secretChecks ?? []);
  }

  cloneButton.onclick = async () => {
    const sourceAppName = cloneSelect.value;
    if (!sourceAppName) return;
    cloneMessage.textContent = "";
    cloneButton.disabled = true;
    try {
      const result = await loadDeployConf(state.opsDir, sourceAppName);
      if (!result.found) {
        cloneMessage.textContent = `${sourceAppName} has no deploy.conf to clone from.`;
        return;
      }
      // Keep this game's own APP_NAME (it's tied to the games/ directory
      // already being created) — clone everything else, then let the
      // operator adjust whatever needs to stay unique (DB_NAME especially,
      // since two games sharing one would collide on the same droplet).
      fillForm({ ...result.conf, appName: inputs.appName!.value });
      cloneMessage.textContent = `Cloned from ${sourceAppName} — review DB_NAME and other fields before saving.`;
    } catch (err) {
      cloneMessage.textContent = `Error: ${err instanceof Error ? err.message : String(err)}`;
    } finally {
      cloneButton.disabled = false;
    }
  };

  // Saving does NOT go through the form's submit event. On the Holocron the
  // desktop app shows this page inside a sandboxed frame without allow-forms
  // (remoteApp.ts keeps it that tight on purpose), and such a frame never
  // fires "submit" at all — the Save click silently did nothing. So the
  // button is a plain button, Enter in a field calls save() directly, and the
  // browser's required-field check is run by hand.
  async function save() {
    message.textContent = "";
    if (!form.reportValidity()) {
      message.textContent = "Fill in the required fields first.";
      return;
    }
    // Belt-and-suspenders alongside the dataset.disabled/pointer-events
    // block below: that's a CSS-level block, which stops clicks but not a
    // keyboard Enter from a focused field.
    if (configLocked()) {
      message.textContent = "Can't save while a deploy or teardown is running for this game.";
      return;
    }
    const missingURL = enabledChecksMissingURL();
    if (missingURL.length > 0) {
      message.textContent = `Enter a check URL for ${missingURL.join(", ")}, or untick "Enable key check".`;
      return;
    }
    try {
      const conf = currentConf();
      if (state.deployConfFound) {
        await saveDeployConf(state.opsDir, state.appName, conf);
      } else {
        await createDeployConf(state.opsDir, state.appName, conf);
        state.deployConfFound = true;
        // The games/appName directory (and this game's entry in the
        // sidebar) didn't exist until createDeployConf just made it.
        await refreshGames();
      }
      state.deployConf = conf;
      message.textContent = "Saved.";
      notify();
    } catch (err) {
      message.textContent = `Error: ${String(err)}`;
    }
  }

  saveButton.onclick = () => void save();
  // Enter in a text field saves, as it did with a submit button — but not in
  // a textarea (newline), or on a button/checkbox/select (their own keys).
  form.onkeydown = (e) => {
    if (e.key !== "Enter" || e.isComposing) return;
    const target = e.target;
    if (target instanceof HTMLInputElement && (target.type === "text" || target.type === "password")) {
      e.preventDefault();
      void save();
    }
  };
  // Never let the form navigate the page, however it ends up submitted.
  form.onsubmit = (e) => e.preventDefault();

  // Tracks which game the form fields currently reflect, so switching games
  // repopulates them (or clears them, for a brand new game) exactly once —
  // re-running fillForm() on every render would also wipe out whatever the
  // operator is mid-typing in an unsaved form. Gated on !state.loadingGame
  // too: chooseApp() sets state.appName and notifies immediately, before
  // its async loadDeployConf() call resolves, so a naive appName-only guard
  // fills the form from a still-null state.deployConf and then never
  // refills once the real one arrives (formForApp already "matches" by
  // then).
  let formForApp: string | null = null;

  function render() {
    const locked = configLocked();
    el.dataset.disabled = state.appName && !locked ? "false" : "true";
    saveButton.textContent = locked
      ? "Deploy/teardown running…"
      : state.deployConfFound
        ? "Save deploy.conf"
        : "Create deploy.conf";
    if (!state.loadingGame && state.appName !== formForApp) {
      formForApp = state.appName;
      cloneMessage.textContent = "";
      // A brand new, not-yet-saved game starts blank rather than showing
      // whichever game's config happened to be loaded before it — only
      // APP_NAME is pre-filled, from the games/ directory name being
      // created, since leftover values here (especially GIT_REPO) would be
      // easy to save by mistake without noticing they're stale.
      fillForm(state.deployConf ?? { ...emptyConf, appName: state.appName });
    }

    cloneWrap.style.display = state.deployConfFound ? "none" : "";
    if (!state.deployConfFound) {
      const others = state.games.filter((g) => g !== state.appName);
      const key = others.join(" ");
      // Only rebuild the option list when it's actually stale — this
      // render() can rerun for unrelated reasons (e.g. a background
      // deploy's log line elsewhere calling notify()), and rebuilding on
      // every call would reset the operator's current dropdown selection
      // back to the first option each time.
      if (cloneSelect.dataset.key !== key) {
        cloneSelect.dataset.key = key;
        const previouslySelected = cloneSelect.value;
        cloneSelect.innerHTML = "";
        if (others.length === 0) {
          const opt = document.createElement("option");
          opt.textContent = "No other games to clone from";
          opt.disabled = true;
          cloneSelect.appendChild(opt);
        } else {
          for (const name of others) {
            const opt = document.createElement("option");
            opt.value = name;
            opt.textContent = name;
            cloneSelect.appendChild(opt);
          }
          if (others.includes(previouslySelected)) cloneSelect.value = previouslySelected;
        }
      }
      cloneButton.disabled = others.length === 0;
    }

    // Prefix edits should refresh the resolved-name hints on extra-env rows
    // without rebuilding them (that would wipe in-progress typing).
    for (const row of extraEnvRows) updateRowResolved(row);
  }

  render();
  return { el, render };
}
