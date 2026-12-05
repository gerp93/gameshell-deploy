import { createConnectionSwitcher } from "./connectionSwitcher";
import { icon } from "./icons";

// The header, the same on this computer and on a deploy server: the brand, the
// scope bar right after it (always in the same place, whatever the window shows
// below), and the other controls at the right. Inside the desktop app's window
// the web UI's own header is hidden by style.css (`html.framed`), since the
// window's header above the frame already has the title, theme and version. The
// caller passes only the controls that make sense for what it shows.
export function createAppHeader(actions: HTMLElement[]): HTMLElement {
  const header = document.createElement("header");
  header.className = "app-header";
  const brand = document.createElement("div");
  brand.className = "brand";
  const mark = document.createElement("span");
  mark.className = "brand-mark";
  mark.append(icon("rocket"));
  const title = document.createElement("h1");
  title.textContent = "gameshell-deploy";
  brand.append(mark, title);
  const headerActions = document.createElement("div");
  headerActions.className = "header-actions";
  headerActions.append(...actions);
  header.append(brand, createConnectionSwitcher(), headerActions);
  return header;
}
