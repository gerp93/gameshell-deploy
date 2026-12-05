import type { ExitInfo, LogLine } from "./api";
import { getGameRun, type RunKind } from "./state";
import { onLine, onFinish } from "./runTracking";
import { icon } from "./icons";

export interface LogPane {
  el: HTMLDivElement;
  // Call whenever the selected game changes, or anything else might have
  // touched this game's buffered history (see state.ts's GameRun) — always
  // redraws from that history rather than only on an appName change, so a
  // history cleared elsewhere (a fresh run starting, or the opposing kind's
  // stale log being cleared after this one finishes — see deployPanel.ts/
  // teardownPanel.ts) is reflected the next time anything re-renders,
  // without this pane needing a direct reference to whatever mutated it.
  showGame(appName: string): void;
}

function exitText(info: { code: number; err?: string }): string {
  return info.err ? `-- exited with code ${info.code}: ${info.err} --` : `-- exited with code ${info.code} --`;
}

// kind selects which event stream this pane cares about ("create" for the
// Deploy tab, "delete" for Teardown) — each game's create/delete history is
// tracked separately (see state.ts), so a game's Deploy log never shows its
// past Teardown output or vice versa.
export function createLogPane(kind: RunKind, onFinished: (info: ExitInfo) => void): LogPane {
  const wrap = document.createElement("div");
  wrap.className = "log-wrap";

  const header = document.createElement("div");
  header.className = "log-pane-header";
  const title = document.createElement("span");
  title.className = "log-title";
  title.textContent = "Output";
  const copyButton = document.createElement("button");
  copyButton.type = "button";
  copyButton.className = "link-button";
  copyButton.title = "Copy log to clipboard";
  const copyLabel = document.createTextNode(" Copy");
  copyButton.append(icon("copy"), copyLabel);
  header.append(title, copyButton);

  const el = document.createElement("div");
  el.className = "log-pane";

  wrap.append(header, el);

  let currentApp = "";

  function appendRow(text: string, stderr: boolean) {
    const row = document.createElement("div");
    if (stderr) row.className = "stderr";
    row.textContent = text;
    el.appendChild(row);
  }

  function redraw() {
    el.innerHTML = "";
    const run = getGameRun(kind, currentApp);
    // No history for this game: nothing to show, not an empty black box.
    wrap.hidden = run.lines.length === 0 && !run.lastExit && !run.running;
    for (const line of run.lines) {
      appendRow(line.text, line.stream === "stderr");
    }
    if (run.lastExit) {
      appendRow(exitText(run.lastExit), false);
    }
    el.scrollTop = el.scrollHeight;
  }

  // Built from the same buffered history the log is drawn from, rather than
  // reading el.innerText — innerText's line breaks depend on the element
  // actually being laid out/visible, which a hidden (display:none) panel
  // isn't guaranteed to be.
  function currentText(): string {
    const run = getGameRun(kind, currentApp);
    const parts = run.lines.map((line) => line.text);
    if (run.lastExit) parts.push(exitText(run.lastExit));
    return parts.join("\n");
  }

  copyButton.onclick = () => {
    navigator.clipboard.writeText(currentText()).then(
      () => {
        copyLabel.textContent = " Copied";
        setTimeout(() => (copyLabel.textContent = " Copy"), 1200);
      },
      () => {
        copyButton.title = "Couldn't copy — clipboard access unavailable";
      },
    );
  };

  onLine(kind, (line: LogLine) => {
    if (line.appName !== currentApp) return;
    wrap.hidden = false;
    appendRow(line.text, line.stream === "stderr");
    el.scrollTop = el.scrollHeight;
  });

  onFinish(kind, (info: ExitInfo) => {
    if (info.appName === currentApp) {
      appendRow(exitText(info), false);
      el.scrollTop = el.scrollHeight;
    }
    onFinished(info);
  });

  return {
    el: wrap,
    showGame(appName: string) {
      currentApp = appName;
      redraw();
    },
  };
}
