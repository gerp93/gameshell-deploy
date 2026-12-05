// A pre-fillable secret input (DB user/password, GPG passphrase, extra API
// keys) shared by deployPanel.ts and teardownPanel.ts. Wraps the plumbing
// each of these fields needs:
//   - pre-fill from an environment variable and/or a keyring entry
//   - when both exist and disagree, a radio choice instead of silently
//     preferring one (an environment variable can easily be stale)
//   - a hint line saying where the current value came from, or that the
//     operator typed it themselves and it's about to be saved

import { IS_WEB, type SecretCheckResult } from "./api";
import { secretPlace, secretsSourceLoaded } from "./secretsSource";
import { iconButton, keyLabel } from "./ui";
import { icon } from "./icons";

let nextRadioGroupID = 0;

export interface SecretField {
  wrap: HTMLElement;
  input: HTMLInputElement;
  // Pre-fills from envValue/keyringValue unless the operator has already
  // typed something in (never clobbers a manual edit). Safe to call again
  // (e.g. after switching games) — re-evaluates from scratch.
  applyLoaded(envValue: string, keyringValue: string): void;
  // Clears the field back to its pre-load state (used by "Forget saved
  // secrets" and after a run that didn't opt into "Remember"). A no-op in the
  // web UI, where nothing is typed and the value lives on the server.
  reset(): void;
  // Fills the field again from the last loaded values, after something other
  // than reset() emptied it. Web UI only; does nothing on the desktop.
  reapply(): void;
  // Re-renders the "Typed here…" hint to reflect the current "Remember
  // secrets" checkbox state — call when that checkbox changes, for any
  // field the operator has already typed into.
  refreshTypedHint(remember: boolean): void;
  // Attaches a check to run against the current value (the deploy.conf
  // request — see secretcheck.go); null removes it. Only fields whose key has
  // a check enabled should get one. showButton adds a per-field "Test key"
  // button; the Deploy tab passes false because it has one shared "Test all
  // keys" button instead.
  setChecker(check: ((value: string) => Promise<SecretCheckResult>) | null, showButton?: boolean): void;
  hasChecker(): boolean;
  // Runs the check now, exactly as clicking the button does, and returns the
  // result; null when there is no checker or the field is empty.
  runCheck(): Promise<SecretCheckResult | null>;
  // Shows this field as not tested, with the reason (no check enabled, or the
  // field is empty).
  showSkipped(reason: string): void;
  // Drops the last check result — for when what it tested has since changed.
  clearCheck(): void;
}

export function createSecretField(
  labelText: string,
  type: "text" | "password",
  onInput: () => void,
  // Fired whenever the field's value is set from a source (initial
  // pre-fill or a radio switch) — never from manual typing. Only
  // teardownPanel.ts needs this, to keep its separate "confirm passphrase"
  // field in sync with a source-selected value without also auto-filling
  // it while the operator is typing (which would defeat its purpose as a
  // typo check).
  onSourceSelect?: () => void,
): SecretField {
  const wrap = document.createElement("div");
  wrap.className = "field secret-field";
  const label = keyLabel(labelText);
  // Where the value in the box came from, at a glance: Environment, Keychain,
  // Typed, or Empty. The hint line underneath says the same in words.
  const sourceTag = document.createElement("span");
  sourceTag.className = "tag tag-neutral source-tag";
  sourceTag.hidden = true;
  const labelRow = document.createElement("div");
  labelRow.className = "field-label-row";
  labelRow.append(label, sourceTag);
  const input = document.createElement("input");
  input.id = `secret-${nextRadioGroupID}`;
  label.htmlFor = input.id;
  input.autocomplete = "off";
  input.spellcheck = false;
  input.setAttribute("autocapitalize", "off");
  if (type === "password") input.type = "password";
  // Show/hide for a password, so a pre-filled value can be checked by eye.
  const inputRow = document.createElement("div");
  inputRow.className = "input-with-action";
  inputRow.append(input);
  if (type === "password") {
    const reveal = iconButton("eye", "Show value", "icon-button reveal-button");
    reveal.onclick = () => {
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      reveal.replaceChildren(icon(show ? "eyeOff" : "eye"));
      reveal.title = show ? "Hide value" : "Show value";
      reveal.setAttribute("aria-label", reveal.title);
    };
    inputRow.append(reveal);
  }

  function setSourceTag(kind: "env" | "keyring" | "both" | "typed" | "") {
    const text = { env: "Environment", keyring: "Keychain", both: "Env = keychain", typed: "Typed", "": "" }[kind];
    sourceTag.hidden = IS_WEB || !text;
    sourceTag.textContent = text;
    sourceTag.className = `tag source-tag ${kind === "typed" ? "tag-accent" : "tag-neutral"}`;
  }
  // The web UI never takes a secret from the browser: the server reads its own
  // environment, and the field only shows whether a value is set there.
  if (IS_WEB) input.readOnly = true;
  // The web UI shows no field at all (nothing can be typed or revealed there):
  // webStatus below says whether the server has the secret and where to edit it.
  if (IS_WEB) inputRow.hidden = true;

  const radioGroup = document.createElement("div");
  radioGroup.className = "source-radio-group segmented small";
  radioGroup.setAttribute("role", "radiogroup");
  radioGroup.setAttribute("aria-label", "Which saved value to use");
  radioGroup.hidden = true;
  const radioName = `secret-source-${nextRadioGroupID++}`;

  const envOption = document.createElement("label");
  envOption.className = "source-radio-option segment";
  const envRadio = document.createElement("input");
  envRadio.type = "radio";
  envRadio.name = radioName;
  envRadio.value = "env";
  envOption.append(envRadio, document.createTextNode("Environment variable"));

  const keyringOption = document.createElement("label");
  keyringOption.className = "source-radio-option segment";
  const keyringRadio = document.createElement("input");
  keyringRadio.type = "radio";
  keyringRadio.name = radioName;
  keyringRadio.value = "keyring";
  keyringOption.append(keyringRadio, document.createTextNode("OS keychain"));

  radioGroup.append(envOption, keyringOption);

  const hint = document.createElement("p");
  hint.className = "hint source-label";
  hint.hidden = IS_WEB;

  // Web UI only: "✓ Set — …" or "✗ Not set — …", naming the place to edit it.
  const webStatus = document.createElement("span");
  webStatus.className = "secret-status";
  webStatus.hidden = !IS_WEB;
  // One compact line per secret: name, state, and any key-test result.
  if (IS_WEB) wrap.classList.add("secret-row");
  function paintWebStatus(isSet: boolean) {
    webStatus.className = `secret-status ${isSet ? "ok" : "fail"}`;
    // Each line names the secret's exact place in the store, so it is clear where
    // to edit it; the Reload secrets row above explains the rest.
    const place = secretPlace(labelText.split(" ")[0]);
    webStatus.textContent = isSet ? `✓ Set — ${place}` : `✗ Not set — add it at ${place}, then Reload secrets`;
  }

  const checkRow = document.createElement("div");
  checkRow.className = "secret-check-row";
  checkRow.hidden = true;
  const checkButton = document.createElement("button");
  checkButton.type = "button";
  checkButton.className = "secondary";
  checkButton.textContent = "Test key";
  const checkResult = document.createElement("span");
  checkResult.className = "secret-check-result";
  checkRow.append(checkButton, checkResult);

  let checker: ((value: string) => Promise<SecretCheckResult>) | null = null;
  // Bumped whenever the value changes or a new check starts, so a slow check
  // for an old value can't paint its verdict next to a newer one.
  let checkToken = 0;

  function clearCheckResult() {
    checkToken++;
    checkResult.textContent = "";
    checkResult.className = "secret-check-result";
    // With no checker (and so nothing to click) an empty row is just noise.
    if (!checker) checkRow.hidden = true;
  }

  function showCheckResult(result: SecretCheckResult) {
    const labels = { ok: "✓ Pass", invalid: "✗ Failed", unverified: "? Couldn't verify", none: "– Skipped" } as const;
    checkResult.className = `secret-check-result ${result.status === "ok" ? "ok" : result.status === "invalid" ? "fail" : ""}`.trim();
    checkResult.textContent = `${labels[result.status]}${result.detail ? ` — ${result.detail}` : ""}`;
  }

  function showSkipped(reason: string) {
    checkToken++;
    checkRow.hidden = false;
    checkResult.className = "secret-check-result";
    checkResult.textContent = `– Skipped — ${reason}`;
  }

  async function runCheck(): Promise<SecretCheckResult | null> {
    if (!checker || !input.value.trim()) return null;
    const token = ++checkToken;
    checkButton.disabled = true;
    checkResult.className = "secret-check-result";
    checkResult.textContent = "Testing…";
    let result: SecretCheckResult;
    try {
      result = await checker(input.value);
    } catch (err) {
      result = {
        status: "unverified",
        detail: `Couldn't run the check: ${err instanceof Error ? err.message : String(err)}`,
        host: "",
      };
    }
    checkButton.disabled = false;
    if (token === checkToken) showCheckResult(result);
    return result;
  }

  checkButton.onclick = () => {
    if (!input.value.trim()) {
      checkResult.className = "secret-check-result";
      checkResult.textContent = "Enter a key first.";
      return;
    }
    void runCheck();
  };

  function setChecker(check: ((value: string) => Promise<SecretCheckResult>) | null, showButton = true) {
    checker = check;
    checkButton.hidden = !showButton;
    checkRow.hidden = check === null;
    clearCheckResult();
  }

  let lastEnvValue = "";
  let lastKeyringValue = "";
  let manuallyTyped = false;

  function selectSource(source: "env" | "keyring") {
    input.value = source === "env" ? lastEnvValue : lastKeyringValue;
    manuallyTyped = false;
    // Typing may have narrowed the choices to the sources that have a value;
    // the usual rule is to show the choice only when the two disagree.
    envOption.hidden = false;
    keyringOption.hidden = false;
    radioGroup.hidden = !(lastEnvValue && lastKeyringValue && lastEnvValue !== lastKeyringValue);
    clearCheckResult();
    setSourceTag(source);
    hint.textContent =
      source === "env"
        ? IS_WEB
          ? "Set in the server's environment. The value stays on the server and is never sent to this browser."
          : "Pre-filled from an environment variable on this computer."
        : "Pre-filled from the OS keychain (saved via \"Remember secrets\").";
  }

  envRadio.onchange = () => {
    if (envRadio.checked) {
      selectSource("env");
      onSourceSelect?.();
    }
  };
  keyringRadio.onchange = () => {
    if (keyringRadio.checked) {
      selectSource("keyring");
      onSourceSelect?.();
    }
  };

  input.oninput = () => {
    manuallyTyped = true;
    clearCheckResult();
    // Typing overrides the pre-filled value, but must not make the saved one
    // unreachable: keep a way back to each source that has a value. (Hiding
    // the choice here is how a keychain value that was still saved could no
    // longer be selected.)
    envOption.hidden = !lastEnvValue;
    keyringOption.hidden = !lastKeyringValue;
    envRadio.checked = false;
    keyringRadio.checked = false;
    radioGroup.hidden = !(lastEnvValue || lastKeyringValue);
    hint.textContent = input.value
      ? 'Typed here — will be saved to the OS keychain if "Remember secrets" is checked.'
      : "";
    setSourceTag(input.value ? "typed" : "");
    onInput();
  };

  function applyLoaded(envValue: string, keyringValue: string) {
    lastEnvValue = envValue;
    lastKeyringValue = keyringValue;
    if (IS_WEB) void secretsSourceLoaded.then(() => paintWebStatus(lastEnvValue !== ""));
    if (input.value || manuallyTyped) return;
    if (envValue && keyringValue && envValue !== keyringValue) {
      radioGroup.hidden = false;
      envRadio.checked = true;
      keyringRadio.checked = false;
      selectSource("env");
      onSourceSelect?.();
    } else if (envValue || keyringValue) {
      radioGroup.hidden = true;
      selectSource(envValue ? "env" : "keyring");
      // Same value in both places: no choice to offer, but say so — otherwise
      // the hint reads as if the keychain has nothing saved for this field.
      if (envValue && keyringValue) {
        hint.textContent = "Pre-filled — an environment variable and the OS keychain both hold this same value.";
        setSourceTag("both");
      }
      onSourceSelect?.();
    } else if (IS_WEB) {
      hint.textContent = "Not set in the server's environment. Add it to the service's secrets and restart; it cannot be entered here.";
    }
  }

  function reset() {
    if (IS_WEB) return;
    input.value = "";
    lastEnvValue = "";
    lastKeyringValue = "";
    manuallyTyped = false;
    radioGroup.hidden = true;
    envOption.hidden = false;
    keyringOption.hidden = false;
    hint.textContent = "";
    setSourceTag("");
    clearCheckResult();
  }

  function refreshTypedHint(remember: boolean) {
    if (!manuallyTyped) return;
    hint.textContent = input.value
      ? remember
        ? 'Typed here — will be saved to the OS keychain if "Remember secrets" is checked.'
        : 'Typed here — check "Remember secrets on this computer" to save this for next time.'
      : "";
  }

  wrap.append(labelRow, inputRow, radioGroup, hint, webStatus, checkRow);
  return {
    wrap,
    input,
    applyLoaded,
    reset,
    reapply: () => {
      if (IS_WEB) applyLoaded(lastEnvValue, lastKeyringValue);
    },
    refreshTypedHint,
    setChecker,
    hasChecker: () => checker !== null,
    runCheck,
    showSkipped,
    clearCheck: clearCheckResult,
  };
}
