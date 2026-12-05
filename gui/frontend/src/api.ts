// Thin wrappers around the Go backend. Keeping every backend call behind this
// module means the rest of the frontend never talks to it directly.
//
// Two transports, one API: inside the Wails desktop shell the calls go to the
// bound methods (window.go.main.App.<Method>) and the script log/exit events
// arrive through the Wails runtime; in a browser (the headless web server, see
// gui/web) the same calls are POST api/<Method> with a JSON array of arguments,
// and the events arrive as Server-Sent Events from api/events. The server marks
// its pages with <meta name="gsd-web">, which is how the two are told apart.

/** True when running in a browser served by the web server, not the desktop shell. */
export const IS_WEB: boolean = document.querySelector('meta[name="gsd-web"]') !== null;

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Anything = any;

if (IS_WEB) document.documentElement.classList.add("web");

/**
 * True when this web UI is shown inside another page's frame, which for this
 * server means the desktop app's window: it draws its own header (title, scope
 * bar, theme, version) above the frame, so style.css drops this page's copies
 * under `html.framed`. A page opened on its own (a browser tab, an installed
 * app) is its own top window and is unchanged. Older server builds do not set
 * the class and just keep showing their header.
 */
export const IS_FRAMED: boolean = IS_WEB && window.self !== window.top;
if (IS_FRAMED) document.documentElement.classList.add("framed");

async function rpc(method: string, args: unknown[]): Promise<Anything> {
  const res = await fetch(`api/${method}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(args),
    cache: "no-store",
  });
  let body: Anything = null;
  try {
    body = await res.json();
  } catch {
    // Not JSON (e.g. a proxy error page): reported below by status.
  }
  if (!res.ok) {
    throw new Error(body?.error ?? `${method}: HTTP ${res.status}`);
  }
  return body;
}

// Backend.<Method>(...args) calls the Go method of that name on either transport.
const Backend: Record<string, (...args: Anything[]) => Promise<Anything>> = new Proxy(
  {},
  {
    get:
      (_target, method: string) =>
      (...args: unknown[]) =>
        IS_WEB ? rpc(method, args) : (window as Anything).go.main.App[method](...args),
  },
);

const sseListeners = new Map<string, Array<(data: Anything) => void>>();
let eventSource: EventSource | null = null;

function EventsOn(event: string, handler: (data: Anything) => void): void {
  if (!IS_WEB) {
    (window as Anything).runtime.EventsOnMultiple(event, handler, -1);
    return;
  }
  eventSource ??= new EventSource("api/events");
  const known = sseListeners.get(event);
  if (known) {
    known.push(handler);
    return;
  }
  sseListeners.set(event, [handler]);
  eventSource.addEventListener(event, (e) => {
    const data = JSON.parse((e as MessageEvent<string>).data);
    for (const fn of sseListeners.get(event) ?? []) fn(data);
  });
}

export interface Settings {
  lastAppName: string;
  theme: string;
  rememberSecrets: boolean;
  // The saved servers and the active scope ("" / "local" or a server id); see
  // connectionSwitcher.ts. connection/holocronURL are the old single-server keys.
  servers?: SavedServer[];
  activeScope?: string;
  connection: string;
  holocronURL: string;
}

// One saved server: a stable id, the name shown in the UI, its web UI address.
export interface SavedServer {
  id: string;
  name: string;
  url: string;
}

// The desktop window's scope (desktop shell only; the web UI is already a
// server's page and has no such choice): "local" or the id of a saved server.
export interface ConnectionInfo {
  scope: string;
  servers: SavedServer[];
  /**
   * Whether "This computer" is offered in the scope bar: always when no server is
   * saved; once one is, only while allowLocalFallback is on (or for a run started
   * with --local). Decided in Go (connection/shell.go).
   */
  localAllowed: boolean;
  /** The saved "also allow deploying from this computer (fallback)" checkbox. */
  allowLocalFallback: boolean;
  suggested: SavedServer; // offered, clearable, in the Add server dialog; never saved on its own
}

export interface SecretsBundle {
  sqlUser: string;
  sqlPassword: string;
  gpgPassphrase: string;
  extraEnv: ExtraEnvVar[];
}

// loadSecrets returns both possible sources unmerged, rather than picking a
// winner, so the GUI can offer a choice when both an environment variable
// and a keyring entry exist for the same secret (and disagree).
export interface LoadedSecrets {
  env: SecretsBundle;
  keyring: SecretsBundle;
}

// A pre-deploy key check saved as SECRET_CHECK_<name> in deploy.conf. name is
// the EXTRA_ENV_VARS entry without its '+'; spec is "URL|Header: value|...".
export interface SecretCheckEntry {
  name: string;
  spec: string;
}

export interface DeployConf {
  appName: string;
  envVarPrefix: string;
  dbName: string;
  httpPort: string;
  gitRepo: string;
  gitUpstream: string;
  gitBranch: string;
  // "" or "digitalocean" (default), or "holocron" (the home server). The
  // holocron* fields only apply to the latter.
  target: string;
  // Where the game was last deployed (games/APP/deployed-to), "" when never
  // recorded. Read-only: the config form never saves it.
  deployedTo: string;
  holocronHostPort: string;
  holocronFunnelPort: string;
  holocronBind: string;
  holocronCpus: string;
  holocronMemory: string;
  dropletRegion: string;
  dropletImage: string;
  dropletSize: string;
  extraEnvVars: string;
  maxUptimeHours: string;
  secretChecks: SecretCheckEntry[];
}

export interface DeployConfResult {
  found: boolean;
  conf: DeployConf;
}

export interface CheckResult {
  name: string;
  ok: boolean;
  detail: string;
}

// Per-game checks (e.g. that its git repos are reachable). A failure here only
// concerns that game; it never gates other games or the tool-wide checks.
export interface GameChecks {
  game: string;
  checks: CheckResult[];
}

export interface PreflightResult {
  wslBlocking: boolean;
  checks: CheckResult[];
  games: GameChecks[];
}

export interface LogLine {
  appName: string;
  stream: "stdout" | "stderr";
  text: string;
}

export interface ExitInfo {
  appName: string;
  code: number;
  err?: string;
}

export interface StatusResult {
  dropletExists: boolean;
  appExists: boolean;
  appURL: string;
  // RFC 3339 time the game came up (see StatusResult in scriptrunner.go);
  // "" when nothing is deployed.
  upSince: string;
  // True for a game on the home server. There dropletExists means "its
  // database exists" and appExists "its container exists".
  holocron: boolean;
  // Whether Tailscale Funnel is serving the game (home server only).
  funnelOn: boolean;
}

// One game's row from listGameStatuses — everything the sidebar needs about a
// game without selecting it.
export interface GameStatus {
  game: string;
  hasConf: boolean;
  maxUptimeHours: number;
  status: StatusResult;
  // Set when the status could not be read (e.g. the home server is off).
  error: string;
}

export interface UpdateInfo {
  available: boolean;
  version: string;
}

// Month-to-date usage for the whole DO account (amounts are DO's decimal
// strings, USD). generatedAt is when DO last computed it, not "now".
export interface BalanceResult {
  monthToDateUsage: string;
  accountBalance: string;
  generatedAt: string;
}

export interface TierOption {
  number: number;
  slug: string;
  appSize: string;
  label: string;
}

export interface RegionOption {
  slug: string;
  name: string;
}

export interface ExtraEnvVar {
  key: string;
  value: string;
}

// Result of testing an extra API key against its SECRET_CHECK_* line in
// deploy.conf. Only "invalid" should stop a deploy — "unverified" means the
// service couldn't answer clearly (network, rate limit), not that the key is bad.
export interface SecretCheckResult {
  status: "ok" | "invalid" | "unverified" | "none";
  detail: string;
  host: string;
}

export interface CreateRequest {
  opsDir: string;
  appName: string;
  sshKeyName: string;
  tier: string;
  // Empty means "use deploy.conf's DROPLET_REGION"; otherwise overrides it
  // for this deploy only.
  region: string;
  // Empty means "use deploy.conf's TARGET"; "digitalocean" or "holocron"
  // overrides it for this deploy only (never written back to deploy.conf;
  // create.sh records where the game ended up in games/APP/deployed-to).
  target: string;
  autoYes: boolean;
  sqlUser: string;
  sqlPassword: string;
  gpgPassphrase: string;
  extraEnv: ExtraEnvVar[];
}

export interface DeleteRequest {
  opsDir: string;
  appName: string;
  backup: "yes" | "no" | "";
  sshKeyName: string;
  gpgPassphrase: string;
}

export interface RedeployRequest {
  opsDir: string;
  appName: string;
  backup: "yes" | "no" | "";
  sshKeyName: string;
  gpgPassphrase: string;
  forceRebuild: boolean;
}

// What `redeploy.sh --check` reports: whether the branch has code newer than
// what's deployed. "behind" means there's something new to ship; a redeploy is
// allowed in every state. commits is -1 when it couldn't be counted.
export interface RedeployCheck {
  state: "current" | "behind" | "unknown" | "no-app";
  deployed: string;
  latest: string;
  commits: number;
  branch: string;
  note: string;
  // "file: line" for each destructive SQL line the new commits add.
  destructiveSql: string[];
}

export const loadSettings = (): Promise<Settings> => Backend.LoadSettings();
export const setRememberSecrets = (remember: boolean): Promise<void> => Backend.SetRememberSecrets(remember);
export const loadSecrets = (extraNames: string[]): Promise<LoadedSecrets> =>
  Backend.LoadSecrets(extraNames) as Promise<LoadedSecrets>;
export const saveSecrets = (bundle: SecretsBundle): Promise<void> =>
  Backend.SaveSecrets(bundle as never);
export const forgetSecrets = (extraNames: string[]): Promise<void> => Backend.ForgetSecrets(extraNames);
export const checkExtraSecret = (
  opsDir: string,
  appName: string,
  envName: string,
  value: string,
): Promise<SecretCheckResult> => Backend.CheckExtraSecret(opsDir, appName, envName, value) as Promise<SecretCheckResult>;
// Tests a check spec that may not be saved yet (the Config tab's editor).
export const testSecretCheck = (spec: string, value: string): Promise<SecretCheckResult> =>
  Backend.TestSecretCheck(spec, value) as Promise<SecretCheckResult>;
export const getConnection = (): Promise<ConnectionInfo> => Backend.GetConnection() as Promise<ConnectionInfo>;
export const selectScope = (scope: string): Promise<ConnectionInfo> => Backend.SelectScope(scope) as Promise<ConnectionInfo>;
export const addServer = (name: string, url: string): Promise<ConnectionInfo> =>
  Backend.AddServer(name, url) as Promise<ConnectionInfo>;
export const updateServer = (id: string, name: string, url: string): Promise<ConnectionInfo> =>
  Backend.UpdateServer(id, name, url) as Promise<ConnectionInfo>;
export const setLocalFallback = (allow: boolean): Promise<ConnectionInfo> =>
  Backend.SetLocalFallback(allow) as Promise<ConnectionInfo>;
export const removeServer = (id: string): Promise<ConnectionInfo> => Backend.RemoveServer(id) as Promise<ConnectionInfo>;
/** What asking a saved server found: whether it answers and whether it allows being shown in a frame. */
export interface ConnectionCheck {
  ok: boolean;
  error?: string;
  url: string;
  canFrame: boolean;
  frameNote?: string;
}
export const checkServer = (id: string): Promise<ConnectionCheck> => Backend.CheckServer(id) as Promise<ConnectionCheck>;
export const getVersion = (): Promise<string> => Backend.GetVersion();
// Where the web server's secrets live and whether it can reload them. Only
// meaningful in the web UI (web is false on the desktop app, which keeps its
// secrets in the OS keychain and shows nothing extra).
export interface SecretsInfo {
  web: boolean;
  source: string;
  path: string;
  canReload: boolean;
}
export const getSecretsInfo = (): Promise<SecretsInfo> => Backend.GetSecretsInfo() as Promise<SecretsInfo>;
// Restarts the web server so it reads its secrets again; rejects while a run is
// in progress.
export const reloadSecrets = (): Promise<void> => Backend.ReloadSecrets();
// The DigitalOcean reaper (web server only; enabled is false on the desktop app
// and the panel never renders there). Entries are the reaper's JSON log lines.
export interface ReaperEntry {
  time: string;
  mode: string;
  type: string;
  name: string;
  id: string;
  age: string;
  region: string;
  outcome: string;
  error?: string;
  droplet?: string;
  // The allowed app a droplet belongs to, or "unknown".
  app?: string;
  // Not an error: where a backup went, or that none is taken.
  note?: string;
  // Who asked, on a refusal.
  login?: string;
}
export interface ReaperPass {
  time: string;
  mode: string;
  summary: string;
  entries: ReaperEntry[];
}
export interface ReaperStatus {
  enabled: boolean;
  mode: string;
  interval: string;
  maxAge: string;
  tokenPresent: boolean;
  running: boolean;
  lastRun: string;
  nextRun: string;
  lastPass: ReaperPass | null;
  recent: ReaperEntry[];
  warnings: string[];
  // Requests the allowed-apps list turned away, newest first.
  refusals: ReaperEntry[];
  allowedApps: string[];
  // Droplets the last pass kept because their database could not be backed up.
  backupFailures: number;
}
export const getReaperStatus = (): Promise<ReaperStatus> => Backend.GetReaperStatus() as Promise<ReaperStatus>;
// Runs one pass now, in the configured mode (report mode only lists).
export const runReaperNow = (): Promise<ReaperStatus> => Backend.RunReaperNow() as Promise<ReaperStatus>;
export const configuredSecretChecks =(opsDir: string, appName: string, envNames: string[]): Promise<string[]> =>
  Backend.ConfiguredSecretChecks(opsDir, appName, envNames);
export const getOpsDir =(): Promise<string> => Backend.GetOpsDir();
export const openOpsDir = (opsDir: string): Promise<void> => Backend.OpenOpsDir(opsDir);
export const listGames = (opsDir: string): Promise<string[]> => Backend.ListGames(opsDir);
export const selectApp = (appName: string): Promise<void> => Backend.SelectApp(appName);
export const setTheme = (theme: string): Promise<void> => Backend.SetTheme(theme);
export const hasBackups = (opsDir: string, appName: string): Promise<boolean> => Backend.HasBackups(opsDir, appName);
export const openBackupsFolder = (opsDir: string, appName: string): Promise<void> => Backend.OpenBackupsFolder(opsDir, appName);
export const deleteGame = (opsDir: string, appName: string): Promise<void> => Backend.DeleteGame(opsDir, appName);
export const renameGame = (opsDir: string, oldName: string, newName: string): Promise<void> =>
  Backend.RenameGame(opsDir, oldName, newName);

export const loadDeployConf = (opsDir: string, appName: string): Promise<DeployConfResult> =>
  Backend.LoadDeployConf(opsDir, appName);
export const createDeployConf = (opsDir: string, appName: string, conf: DeployConf): Promise<void> =>
  Backend.CreateDeployConf(opsDir, appName, conf as never);
export const saveDeployConf = (opsDir: string, appName: string, conf: DeployConf): Promise<void> =>
  Backend.SaveDeployConf(opsDir, appName, conf as never);

export const runPreflightChecks = (): Promise<PreflightResult> => Backend.RunPreflightChecks();
// The home-server ssh check on its own: the Prerequisites bar only runs it for
// games saved as TARGET=holocron, so a deploy-time override to the home server
// asks for it directly.
export const checkHomeServer = (): Promise<CheckResult> => Backend.CheckHomeServer() as Promise<CheckResult>;
export const listSSHKeys = (opsDir: string): Promise<string[]> => Backend.ListSSHKeys(opsDir);
export const listAvailableTiers = (opsDir: string, appName: string, region: string): Promise<TierOption[]> =>
  Backend.ListAvailableTiers(opsDir, appName, region);
export const listAvailableRegions = (opsDir: string, appName: string): Promise<RegionOption[]> =>
  Backend.ListAvailableRegions(opsDir, appName);
/** The message a framed web UI posts to the desktop app's window to have a link opened in the default browser. */
export const OPEN_URL_MESSAGE = "gsd:open-url";

/** The message the desktop app's window posts to its frame with its theme (a data-theme slug, "" for the default). */
export const THEME_MESSAGE = "gsd:theme";

export const openURL = (url: string): Promise<void> => {
  if (!IS_WEB) return Backend.OpenURL(url);
  if (!/^https?:\/\//i.test(url)) return Promise.resolve();
  // Shown inside the desktop app's window (a frame under its scope bar): the
  // frame has no way to open the default browser, so the window's page does it.
  // Only that page, by its exact origin, gets the message.
  const shell = window.parent !== window ? window.location.ancestorOrigins?.[0] : undefined;
  if (shell) {
    window.parent.postMessage({ type: OPEN_URL_MESSAGE, url }, shell);
    return Promise.resolve();
  }
  // The browser opens links itself; the server has no desktop to open them on.
  window.open(url, "_blank", "noopener,noreferrer");
  return Promise.resolve();
};
export const getBalance = (): Promise<BalanceResult> => Backend.GetBalance();
export const checkStatus = (appName: string): Promise<StatusResult> => Backend.CheckStatus(appName);
export const checkGameStatus = (opsDir: string, game: string): Promise<StatusResult> =>
  Backend.CheckGameStatus(opsDir, game) as Promise<StatusResult>;
// Turns Tailscale Funnel on or off for a home-server game, or reports it.
export const runFunnel = (opsDir: string, game: string, action: "on" | "off" | "status"): Promise<string> =>
  Backend.RunFunnel(opsDir, game, action);
export const listGameStatuses = (opsDir: string, games: string[]): Promise<GameStatus[]> =>
  Backend.ListGameStatuses(opsDir, games) as Promise<GameStatus[]>;

// params: the run's non-secret settings as label/value pairs. The backend
// passes them on in the "run:start" event, so every window watching the same
// deploy server shows them, not only the one that pressed the button.
export type RunParams = Array<[string, string]>;
export const runCreate = (req: CreateRequest, params: RunParams): Promise<void> =>
  Backend.RunCreate(req as never, params as never);
export const runDelete = (req: DeleteRequest, params: RunParams): Promise<void> =>
  Backend.RunDelete(req as never, params as never);
export const runRedeploy = (req: RedeployRequest, params: RunParams): Promise<void> =>
  Backend.RunRedeploy(req as never, params as never);
export const checkRedeploy = (opsDir: string, appName: string): Promise<RedeployCheck> =>
  Backend.CheckRedeploy(opsDir, appName) as Promise<RedeployCheck>;
export const cancelRun = (appName: string): Promise<boolean> => Backend.CancelRun(appName);

// See app.go's CheckForUpdate/ApplyUpdate — this path is not yet verified
// end-to-end against a real tagged release.
export const checkForUpdate = (): Promise<UpdateInfo> => Backend.CheckForUpdate();
export const applyUpdate = (): Promise<void> => Backend.ApplyUpdate();

/** The native menu's "Manage deploy servers…": open the scope bar's dialog, in whichever scope the window is. */
export function onManageServers(handler: () => void): void {
  EventsOn("manage-servers", handler);
}

export function onLog(event: "create:log" | "delete:log" | "redeploy:log", handler: (line: LogLine) => void): void {
  EventsOn(event, handler);
}

export function onExit(event: "create:exit" | "delete:exit" | "redeploy:exit", handler: (info: ExitInfo) => void): void {
  EventsOn(event, handler);
}

export type RunKindName = "create" | "delete" | "redeploy";

/** A create, delete or redeploy started, from this window or any other. */
export interface RunStartInfo {
  kind: RunKindName;
  appName: string;
  params: RunParams | null;
}

export function onRunStart(handler: (info: RunStartInfo) => void): void {
  EventsOn("run:start", handler);
}

/** One game's latest run of one kind, as the deploy server remembers it. */
export interface RunSnapshot {
  kind: RunKindName;
  appName: string;
  running: boolean;
  lines: LogLine[];
  exit?: { code: number; err?: string };
  params?: RunParams | null;
}

/**
 * Web mode only: the server's runs, sent first on every fresh connection
 * (a page load, or a reconnect it can't resume), so a phone opened mid-deploy
 * shows the deploy at once. The desktop app runs its own scripts and never
 * gets one.
 */
export function onRunsSnapshot(handler: (runs: RunSnapshot[]) => void): void {
  EventsOn("runs:snapshot", handler);
}
