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
import { actionBar, choice, el as make, fieldLabel, section, tag, uid } from "./ui";

// True while either script is running for the selected game — deploy.conf
// changing mid-run wouldn't affect that run (create.sh/delete.sh already
// have their own copy of the values), but it would be misleading: the
// operator could edit DB_NAME or GIT_REPO believing it applies to the run
// in progress, when it only takes effect on the next one.
function configLocked(): boolean {
  return (
    isGameRunning("create", state.appName) || isGameRunning("delete", state.appName) || isGameRunning("redeploy", state.appName)
  );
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
  deployedTo: "",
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

// Each field shows a plain name with the deploy.conf key beside it; an
// optional field's default is its placeholder, so a blank box says what it
// falls back to.
type SectionId = "game" | "source" | "do" | "holocron" | "limits";
const fieldDefs: Array<{
  key: TextFieldKey;
  name: string;
  title: string;
  required: boolean;
  group?: FieldGroup;
  section: SectionId;
  placeholder?: string;
  help?: string;
}> = [
  { key: "appName", name: "APP_NAME", title: "App name", required: true, section: "game", help: "Names the droplet/app or container." },
  { key: "envVarPrefix", name: "ENV_VAR_PREFIX", title: "Env var prefix", required: true, section: "game", help: "Must match the game's main.go." },
  { key: "dbName", name: "DB_NAME", title: "Database", required: true, section: "game" },
  { key: "httpPort", name: "HTTP_PORT", title: "HTTP port", required: true, section: "game", placeholder: "8080" },
  { key: "gitRepo", name: "GIT_REPO", title: "Repository", required: true, section: "source", placeholder: "owner/name" },
  { key: "gitBranch", name: "GIT_BRANCH", title: "Branch", required: false, section: "source", placeholder: "repo default" },
  { key: "gitUpstream", name: "GIT_UPSTREAM", title: "Upstream to sync from", required: false, section: "source", placeholder: "optional · owner/name" },
  { key: "dropletRegion", name: "DROPLET_REGION", title: "Region", required: false, group: "do", section: "do", placeholder: "nyc3" },
  {
    key: "dropletSize",
    name: "DROPLET_SIZE",
    title: "Droplet size",
    required: false,
    group: "do",
    section: "do",
    placeholder: "set by the price tier",
    help: "Not used: the price tier picked on Deploy sets the size.",
  },
  { key: "dropletImage", name: "DROPLET_IMAGE", title: "Image", required: false, group: "do", section: "do", placeholder: "centos-stream-10-x64" },
  { key: "holocronHostPort", name: "HOLOCRON_HOST_PORT", title: "Host port", required: false, group: "holocron", section: "holocron", placeholder: "one per game, e.g. 8102" },
  { key: "holocronFunnelPort", name: "HOLOCRON_FUNNEL_PORT", title: "Funnel port", required: false, group: "holocron", section: "holocron", placeholder: "443, 8443 or 10000", help: "Only needed to make it public." },
  { key: "holocronBind", name: "HOLOCRON_BIND", title: "Bind address", required: false, group: "holocron", section: "holocron", placeholder: "only on the box", help: "0.0.0.0 also opens it to your home network." },
  { key: "holocronCpus", name: "HOLOCRON_CPUS", title: "CPUs", required: false, group: "holocron", section: "holocron", placeholder: "1" },
  { key: "holocronMemory", name: "HOLOCRON_MEMORY", title: "Memory", required: false, group: "holocron", section: "holocron", placeholder: "512m" },
  { key: "maxUptimeHours", name: "MAX_UPTIME_HOURS", title: "Uptime reminder (hours)", required: false, section: "limits", placeholder: "no reminder", help: "Flags the game once it has been up longer than this." },
];

export function createConfigForm(): { el: HTMLElement; render: () => void } {
  const el = document.createElement("div");
  el.className = "panel config-panel";
  const intro = make("p", "panel-intro");
  el.appendChild(intro);

  // Only shown while creating a brand new game (state.deployConfFound ===
  // false) — lets the operator start from an existing game's config instead
  // of typing every field by hand, e.g. for a second instance of the same
  // game (see CLAUDE.md: multiple games/ entries can share GIT_REPO with
  // distinct APP_NAME/DB_NAME). Outside the <form> and explicitly
  // type="button" so it can't be triggered by Enter/submit.
  const cloneWrap = document.createElement("div");
  cloneWrap.className = "callout accent clone-box";
  const cloneSelect = document.createElement("select");
  cloneSelect.id = "clone-from";
  const cloneLabel = fieldLabel("Start from another game's config", "", cloneSelect.id);
  const cloneRow = document.createElement("div");
  cloneRow.className = "row nowrap";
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
  // TARGET, as two cards rather than a drop-down: it decides which of the
  // fields below apply.
  const targetName = uid("target");
  const doChoice = choice(targetName, "", "Digital Ocean", "Database droplet + App Platform app. Billed while up.");
  const homeChoice = choice(targetName, "holocron", "Home server", "Docker on the Holocron, private unless you turn on Funnel.");
  const targetSelect = {
    get value(): string {
      return homeChoice.input.checked ? "holocron" : "";
    },
    set value(v: string) {
      homeChoice.input.checked = v === "holocron";
      doChoice.input.checked = v !== "holocron";
    },
  };

  const sections: Record<SectionId, ReturnType<typeof section>> = {
    game: section("Game", "How the game is named and how it reads its settings."),
    source: section("Source code", "Where Digital Ocean or the home server builds it from."),
    do: section("Digital Ocean droplet", "Defaults for the database droplet. Deploy can override the region for one run."),
    holocron: section("Home server", "Container settings on the Holocron."),
    limits: section("Reminders"),
  };
  const whereSection = section("Where it runs", "", "target-section");
  whereSection.title.after(make("code", "field-key", "TARGET"));
  const targetChoices = make("div", "choice-list two");
  targetChoices.append(doChoice.el, homeChoice.el);
  whereSection.body.append(targetChoices);

  const grids = {} as Record<SectionId, HTMLElement>;
  for (const id of Object.keys(sections) as SectionId[]) {
    grids[id] = make("div", "field-grid");
    sections[id].body.append(grids[id]);
  }
  form.append(sections.game.el, sections.source.el, whereSection.el, sections.do.el, sections.holocron.el);
  const inputs: Partial<Record<TextFieldKey, HTMLInputElement>> = {};
  const wrappers: Partial<Record<TextFieldKey, HTMLElement>> = {};

  for (const def of fieldDefs) {
    const wrapper = document.createElement("div");
    wrapper.className = "field";
    const input = document.createElement("input");
    input.id = uid(`conf-${def.key}`);
    input.required = def.required;
    input.autocomplete = "off";
    input.spellcheck = false;
    input.setAttribute("autocapitalize", "off");
    if (def.placeholder) input.placeholder = def.placeholder;
    const label = fieldLabel(def.title, def.name, input.id);
    if (!def.required) label.append(make("span", "field-optional", "optional"));
    wrapper.append(label, input);
    if (def.help) wrapper.append(make("p", "field-help", def.help));
    grids[def.section].appendChild(wrapper);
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
    sections.do.el.style.display = holocron ? "none" : "";
    // Kept visible for a Digital Ocean game (see above), but as an optional
    // extra at the end rather than as if it were this game's target.
    sections.holocron.title.textContent = holocron ? "Home server" : "Home server (only to deploy there once)";
    sections.holocron.el.classList.toggle("muted-section", !holocron);
    if (holocron) whereSection.el.after(sections.holocron.el);
    else sections.limits.el.before(sections.holocron.el);
    if (inputs.holocronHostPort) inputs.holocronHostPort.required = holocron;
    const hostLabel = wrappers.holocronHostPort?.querySelector(".field-optional") as HTMLElement | null;
    if (hostLabel) hostLabel.hidden = holocron;
  }
  doChoice.input.onchange = homeChoice.input.onchange = () => {
    applyTarget();
    markDirty();
  };
  if (inputs.envVarPrefix) {
    inputs.envVarPrefix.oninput = () => {
      for (const row of extraEnvRows) updateRowResolved(row);
    };
  }

  // EXTRA_ENV_VARS is a list of rows (name + optional prefix concat), not a
  // single space-separated field — commas in a pasted list used to fail
  // validation as part of the name. Stored back as the same deploy.conf
  // string create.sh sources ("+NAME" means concat with ENV_VAR_PREFIX).
  const extraEnvCard = section(
    "App secrets",
    "Names only — the values are asked for at deploy time (or come from the environment/keychain) and never written here.",
    "extra-env-section",
  );
  extraEnvCard.title.after(make("code", "field-key", "EXTRA_ENV_VARS"));
  const extraEnvList = document.createElement("div");
  extraEnvList.className = "extra-env-list";
  const extraEnvAdd = document.createElement("button");
  extraEnvAdd.type = "button";
  extraEnvAdd.className = "secondary small";
  extraEnvAdd.textContent = "+ Add secret";
  extraEnvCard.actions.append(extraEnvAdd);
  const extraEmpty = make("p", "hint empty-hint", "None. Add one for each API key the game needs.");
  extraEnvCard.body.append(extraEnvList, extraEmpty);
  form.append(extraEnvCard.el, sections.limits.el);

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
    nameInput.className = "mono";
    nameInput.setAttribute("aria-label", "Variable name");
    nameInput.spellcheck = false;
    nameInput.setAttribute("autocapitalize", "characters");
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
    checkLabel.append(prefixCheck, document.createTextNode(" Add prefix"));
    checkLabel.title = "Prepend ENV_VAR_PREFIX_ to the name";

    const resolved = document.createElement("span");
    resolved.className = "extra-env-resolved";

    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "link-button danger";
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
    enableLabel.append(enableCheck, document.createTextNode(" Key check"));
    enableLabel.title = "Test this key against its service before each deploy";

    const body = document.createElement("div");
    body.className = "secret-check-config";
    body.hidden = !enableCheck.checked;
    const hostHint = document.createElement("p");
    hostHint.className = "hint";

    const urlField = document.createElement("div");
    urlField.className = "field";
    const urlLabel = fieldLabel("Check URL");
    urlLabel.append(make("span", "field-note", "GET, https only"));
    const checkUrl = document.createElement("input");
    checkUrl.type = "text";
    checkUrl.autocomplete = "off";
    checkUrl.placeholder = "https://api.example.com/v1/models?key={KEY}";
    checkUrl.value = parts.url;
    urlField.append(urlLabel, checkUrl);

    const headersField = document.createElement("div");
    headersField.className = "field";
    const headersLabel = fieldLabel("Headers");
    headersLabel.append(make("span", "field-note", "optional, one per line"));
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
      extraEmpty.hidden = extraEnvRows.length > 0;
      markDirty();
    };

    wrap.append(nameInput, checkLabel, enableLabel, remove);
    item.append(wrap, resolved, body);
    extraEnvList.appendChild(item);
    extraEnvRows.push(row);
    extraEmpty.hidden = true;
    updateRowResolved(row);
    if (enableCheck.checked) void prefill();
  }

  extraEnvAdd.onclick = () => {
    addExtraEnvRow();
    extraEnvRows[extraEnvRows.length - 1]?.nameInput.focus();
    markDirty();
  };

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
    extraEmpty.hidden = false;
    for (const entry of parseExtraEnvVars(raw)) {
      addExtraEnvRow(entry, checks.find((c) => c.name === entry.name)?.spec ?? "");
    }
  }

  const saveButton = document.createElement("button");
  saveButton.type = "button";
  saveButton.className = "primary-action";

  // Unsaved edits are flagged in the save bar, which stays on screen.
  const bar = actionBar();
  const dirtyTag = tag("Unsaved changes", "override");
  dirtyTag.hidden = true;
  const message = document.createElement("div");
  message.className = "status-line";
  bar.status.append(dirtyTag, message);
  bar.buttons.append(saveButton);
  let dirty = false;
  function markDirty() {
    if (dirty) return;
    dirty = true;
    dirtyTag.hidden = false;
    message.textContent = "";
  }
  function clearDirty() {
    dirty = false;
    dirtyTag.hidden = true;
  }
  form.addEventListener("input", () => markDirty());
  form.addEventListener("change", () => markDirty());

  el.appendChild(cloneWrap);
  el.appendChild(form);
  el.appendChild(bar.el);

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
    clearDirty();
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
      markDirty();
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
      // The form doesn't edit where the game is deployed (games/APP/deployed-to); keep it.
      state.deployConf = { ...conf, deployedTo: state.deployConf?.deployedTo ?? "" };
      clearDirty();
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
    saveButton.textContent = locked ? "Locked while a run is in progress" : state.deployConfFound ? "Save" : "Create game";
    intro.textContent = state.deployConfFound
      ? `Saved in games/${state.appName}/deploy.conf. Non-secret values only — safe to commit.`
      : "This game has no deploy.conf yet. Fill in the required fields and create it to unlock Deploy.";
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
