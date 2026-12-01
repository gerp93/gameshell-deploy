import { createConnectionSwitcher } from "./connectionSwitcher";

// The header, the same on this computer and on a deploy server: the title, the
// scope bar right after it (always in the same place, whatever the window shows
// below), and the other controls at the right. The caller passes only the
// controls that make sense for what it shows.
export function createAppHeader(actions: HTMLElement[]): HTMLElement {
  const header = document.createElement("header");
  header.className = "app-header";
  const title = document.createElement("h1");
  title.textContent = "gameshell-deploy";
  const headerActions = document.createElement("div");
  headerActions.className = "header-actions";
  headerActions.append(...actions);
  header.append(title, createConnectionSwitcher(), headerActions);
  return header;
}
