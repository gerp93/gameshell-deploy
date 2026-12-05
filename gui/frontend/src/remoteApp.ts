import { OPEN_URL_MESSAGE, THEME_MESSAGE, checkServer, openURL, selectScope, type ConnectionCheck, type ConnectionInfo, type SavedServer } from "./api";
import { createAppControls } from "./appControls";
import { createAppHeader } from "./appHeader";
import { createSpinner } from "./spinner";
import { createThemeSwitcher } from "./themeSwitcher";
import { enableLocalFallback, fallbackConfirmText } from "./localFallback";
import { icon } from "./icons";

// The window when the scope is a deploy server: the same header and scope bar as
// on this computer (appHeader.ts), and below it the server's own web UI in a
// frame. Nothing is injected into the server's page, so the bar cannot be lost
// and works however the page behaves.
//
// The frame is as tight as still works: scripts and the page's own origin (it
// talks to its own server), no forms, popups, modals or top navigation, no
// permissions but the clipboard (the log pane's Copy button). Its page has no
// bridge to this app (Wails drops bridge messages from any other origin) and
// this page's Content-Security-Policy (frame-src, set by the shell, see
// connection/shell.go) lets it show the server's origin only, so a link inside it
// cannot take the frame anywhere else.
//
// The page in the frame hides its own header (the title, theme and version are
// this window's) and follows this window's theme: it is posted to the frame when
// the page loads and whenever the theme changes (see themeSwitcher.ts). A server
// build that predates this ignores the message and keeps its own header and theme.
//
// The server decides whether it may be framed: its web mode forbids that unless
// started with -allow-desktop-app. The shell checks the server's headers first
// (CheckServer) and, when framing is not allowed, says so and offers the page in
// the default browser instead of leaving a blank frame.

const RETRY_SECONDS = 15;
const FRAME_LOAD_TIMEOUT_MS = 25_000;

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

export function startRemoteApp(info: ConnectionInfo, server: SavedServer): void {
  const app = document.getElementById("app")!;
  const origin = new URL(server.url).origin;

  const browserButton = el("button", "secondary");
  browserButton.append(icon("external"), document.createTextNode("Open in browser"));
  browserButton.type = "button";
  browserButton.title = "Open this deploy server's page in your default browser";
  browserButton.onclick = () => void openURL(server.url);
  const { versionLabel, updateButton } = createAppControls();
  for (const node of [versionLabel, updateButton]) node.classList.add("wide-only");
  const header = createAppHeader([createThemeSwitcher(), versionLabel, updateButton, browserButton]);

  const view = el("main", "remote-view");
  const status = el("section", "remote-status");
  const frame = el("iframe", "remote-frame");
  frame.title = `Deploy server ${server.name}`;
  frame.setAttribute("sandbox", "allow-scripts allow-same-origin");
  frame.setAttribute("allow", "clipboard-write");
  frame.referrerPolicy = "no-referrer";
  frame.hidden = true;
  view.append(status, frame);
  app.append(header, view);

  // The theme is whatever data-theme the theme switcher put on this page; the
  // frame is told so its page matches. Posted to the server's origin only.
  const sendTheme = (): void => {
    frame.contentWindow?.postMessage({ type: THEME_MESSAGE, theme: document.documentElement.dataset.theme ?? "" }, origin);
  };
  new MutationObserver(sendTheme).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

  let timer: number | undefined;
  let loadTimer: number | undefined;
  let attempt = 0;

  const clearTimers = (): void => {
    window.clearTimeout(timer);
    window.clearTimeout(loadTimer);
  };

  // The scope bar's active server shows the connection's state as a dot.
  const setLink = (s: "connecting" | "up" | "down"): void => {
    document.documentElement.dataset.link = s;
  };

  const showStatus = (...nodes: Node[]): void => {
    frame.hidden = true;
    status.hidden = false;
    const card = el("div", "status-card");
    const buttons = el("div", "status-buttons");
    for (const n of nodes) (n instanceof HTMLButtonElement ? buttons : card).append(n);
    if (buttons.childElementCount > 0) card.append(buttons);
    status.replaceChildren(card);
  };

  const button = (label: string, onclick: () => void, primary = false): HTMLButtonElement => {
    const b = el("button", primary ? undefined : "secondary", label);
    b.type = "button";
    b.onclick = onclick;
    return b;
  };

  const goLocal = (): void => {
    void selectScope("local")
      .then(() => window.location.assign("/"))
      .catch((err) => window.alert(String(err?.message ?? err)));
  };

  // The way out when the server is down. While this computer is offered in the
  // scope bar it is just that; while it is hidden (the server is the main place)
  // the button turns the fallback setting on, after a confirm that says what that
  // means, so a down server never locks the window out.
  const localButton = (): HTMLButtonElement => {
    if (info.localAllowed) return button("This computer", goLocal);
    return button("Use this computer as fallback", confirmFallback);
  };

  const confirmFallback = (): void => {
    clearTimers();
    attempt++; // drop any check still in flight
    const failure = el("p", "connection-error");
    failure.setAttribute("role", "alert");
    showStatus(
      el("h2", undefined, "Use this computer as a fallback?"),
      el("p", undefined, fallbackConfirmText(server.name)),
      failure,
      button(
        "Yes, use this computer as fallback",
        () => void enableLocalFallback().catch((err) => (failure.textContent = String(err?.message ?? err))),
        true,
      ),
      button("Cancel", connect),
    );
  };

  const connecting = (): void => {
    setLink("connecting");
    showStatus(el("h2", undefined, `Connecting to the deploy server ${server.name}…`), createSpinner("Checking the deploy server…"));
  };

  const unreachable = (res: ConnectionCheck): void => {
    setLink("down");
    let left = RETRY_SECONDS;
    const count = el("p", "dim");
    const tick = (): void => {
      count.textContent = `Trying again in ${left} s`;
      if (left <= 0) {
        connect();
        return;
      }
      left--;
      timer = window.setTimeout(tick, 1000);
    };
    showStatus(
      el("h2", undefined, `Can't reach the deploy server ${server.name}`),
      el("p", "addr", server.url),
      el("p", "dim", res.error || "It did not answer."),
      el(
        "p",
        "dim",
        "Check that the deploy server is on and that this computer can reach it (for example, that Tailscale or your VPN is connected). " +
          `This page tries again by itself every ${RETRY_SECONDS} seconds. To change the address, use the gear next to the scope bar above.`,
      ),
      count,
      button("Try again now", connect, true),
      localButton(),
    );
    tick();
  };

  const blocked = (res: ConnectionCheck): void => {
    setLink("down");
    showStatus(
      el("h2", undefined, `${server.name} can't be shown inside this app yet`),
      el("p", "addr", server.url),
      el(
        "p",
        undefined,
        "The deploy server answers, but its web server does not allow its page to be shown in this app's window" +
          (res.frameNote ? ` (${res.frameNote})` : "") +
          ".",
      ),
      el(
        "p",
        "dim",
        "Update the deploy server's web service to this app's version and start it with the --allow-desktop-app option " +
          "(or set GAMESHELL_DEPLOY_ALLOW_DESKTOP_APP=1), then try again. Until then you can use it in your browser.",
      ),
      button("Open in browser", () => void openURL(server.url), true),
      button("Try again now", connect),
      localButton(),
    );
  };

  const connect = (): void => {
    clearTimers();
    const mine = ++attempt;
    connecting();
    checkServer(server.id)
      .then((res) => {
        if (mine !== attempt) return;
        if (!res.ok) return unreachable(res);
        if (!res.canFrame) return blocked(res);
        // Show the frame only once it has loaded; until then the status stays.
        frame.onload = () => {
          if (mine !== attempt) return;
          window.clearTimeout(loadTimer);
          status.hidden = true;
          frame.hidden = false;
          setLink("up");
          sendTheme();
          frame.focus();
        };
        loadTimer = window.setTimeout(() => {
          if (mine === attempt) unreachable({ ...res, ok: false, error: "The page did not finish loading in time." });
        }, FRAME_LOAD_TIMEOUT_MS);
        frame.src = res.url;
      })
      .catch((err) => {
        if (mine === attempt) unreachable({ ok: false, error: String(err?.message ?? err), url: server.url, canFrame: false });
      });
  };

  // A framed web UI cannot open the default browser itself; it asks this page,
  // which accepts that from its own frame and its server's origin only.
  window.addEventListener("message", (e: MessageEvent) => {
    if (e.source !== frame.contentWindow || e.origin !== origin) return;
    const data = e.data as { type?: unknown; url?: unknown } | null;
    if (!data || data.type !== OPEN_URL_MESSAGE || typeof data.url !== "string") return;
    if (/^https?:\/\//i.test(data.url)) void openURL(data.url);
  });

  connect();
}
