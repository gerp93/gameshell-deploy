import { onLog, onExit, onRunStart, onRunsSnapshot, type ExitInfo, type LogLine } from "./api";
import { appendGameRunLine, clearGameRun, getGameRun, notify, replaceGameRuns } from "./state";

// Routes create:log/create:exit and delete:log/delete:exit events into
// per-game state (see state.ts's GameRun) so multiple games' runs can be in
// flight at once without stepping on each other.
//
// Log *lines* are high-frequency, so they bypass the app-wide notify() —
// logPane.ts subscribes directly via onLine() and appends to the DOM itself
// when the line belongs to the currently-displayed game, rather than
// re-rendering every panel on every line. Exits are infrequent and change
// button/tab state app-wide, so those do call notify().
//
// Listeners are split by kind ("create" vs "delete"): the Deploy panel only
// cares about create:exit, Teardown only about delete:exit — a shared
// listener set would fire a deploy's onFinished callback when an unrelated
// teardown finishes (and vice versa).

type LineListener = (line: LogLine) => void;
type ExitListener = (info: ExitInfo) => void;
type Kind = "create" | "delete" | "redeploy";

const lineListeners: Record<Kind, Set<LineListener>> = { create: new Set(), delete: new Set(), redeploy: new Set() };
const exitListeners: Record<Kind, Set<ExitListener>> = { create: new Set(), delete: new Set(), redeploy: new Set() };

export function onLine(kind: Kind, fn: LineListener): void {
  lineListeners[kind].add(fn);
}

export function onFinish(kind: Kind, fn: ExitListener): void {
  exitListeners[kind].add(fn);
}

function wireKind(
  logEvent: "create:log" | "delete:log" | "redeploy:log",
  exitEvent: "create:exit" | "delete:exit" | "redeploy:exit",
  kind: Kind,
) {
  onLog(logEvent, (line) => {
    getGameRun(kind, line.appName).running = true;
    appendGameRunLine(kind, line);
    for (const fn of lineListeners[kind]) fn(line);
  });

  onExit(exitEvent, (info) => {
    const run = getGameRun(kind, info.appName);
    run.running = false;
    run.lastExit = { code: info.code, err: info.err };
    for (const fn of exitListeners[kind]) fn(info);
    notify();
  });
}

// Call once at startup (see main.ts).
export function initRunTracking(): void {
  wireKind("create:log", "create:exit", "create");
  wireKind("delete:log", "delete:exit", "delete");
  wireKind("redeploy:log", "redeploy:exit", "redeploy");

  // A run started, here or in another window on the same deploy server: show
  // it as running right away, with what it was started with, and drop the
  // history it replaces — the same as the panel that started it does (a new
  // deploy also makes the last teardown's output stale).
  onRunStart((info) => {
    clearGameRun(info.kind, info.appName);
    if (info.kind === "create") clearGameRun("delete", info.appName);
    const run = getGameRun(info.kind, info.appName);
    run.running = true;
    if (info.params && info.params.length > 0) run.params = info.params;
    notify();
  });

  // Web mode: on connecting, take the server's word for every game's runs.
  onRunsSnapshot((runs) => {
    replaceGameRuns(runs);
    notify();
  });
}
