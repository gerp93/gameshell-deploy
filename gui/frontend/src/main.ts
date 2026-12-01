import { IS_WEB, getConnection } from "./api";

// The one start page, for every scope. This computer: the deploy tool itself
// (localApp.ts). A deploy server: the same header with the same scope bar, and
// the server's own web UI in a frame below it (remoteApp.ts). Each is loaded only
// when it is the scope, so a deploy server's window never starts the deploy tool
// (and so never runs a script, checks a balance or reads a game on this computer)
// and this computer's never contacts a server.
async function start(): Promise<void> {
  if (!IS_WEB) {
    try {
      const info = await getConnection();
      const server = info.servers.find((s) => s.id === info.scope);
      if (server) {
        (await import("./remoteApp")).startRemoteApp(info, server);
        return;
      }
    } catch {
      // Without the saved scope the window can only be this computer.
    }
  }
  await import("./localApp");
}

void start();
