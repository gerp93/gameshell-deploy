import { selectScope, setLocalFallback } from "./api";

// "This computer" is the app's own deploy tool. While no deploy server is saved
// it is the only scope. Once a deploy server is saved, the server is the main
// place to deploy and this computer is only a fallback: it is hidden from the
// scope bar unless this setting is ticked (decided in Go, connection/shell.go,
// and reported as ConnectionInfo.localAllowed).

/** The checkbox text in the Deploy servers dialog; the Help menu names it too (connection/native.go). */
export const FALLBACK_LABEL = "Also allow deploying from this computer (fallback)";

/** What the checkbox means, in plain words. */
export const FALLBACK_NOTE =
  "The deploy server is the main place to deploy, so there is one set of settings and backups. This computer is only a " +
  "fallback, for when the deploy server is down. Its settings (games/*/deploy.conf) and encrypted backups are separate " +
  "from the deploy server's, so keep them in step yourself (for example with File Shuttle) before deploying from here. " +
  "This app does not sync them.";

/** What the one-click fallback asks before it turns the setting on. */
export function fallbackConfirmText(serverName: string): string {
  return (
    `Use this computer as a fallback while ${serverName} is unavailable? ` +
    FALLBACK_NOTE +
    ` This ticks "${FALLBACK_LABEL}" in Deploy servers; untick it there to hide this computer again.`
  );
}

/** Turns the fallback setting on and opens this computer. */
export async function enableLocalFallback(): Promise<void> {
  await setLocalFallback(true);
  await selectScope("local");
  window.location.assign("/");
}
