import { IS_FRAMED, THEME_MESSAGE, loadSettings, setTheme } from "./api";

// Slugs must match the `data-theme` values defined in themes.css.
const THEMES: Array<{ slug: string; label: string }> = [
  { slug: "", label: "Default (system)" },
  { slug: "blue-oval", label: "Blue Oval" },
  { slug: "bubblegum", label: "Bubblegum" },
  { slug: "commander-keen", label: "Commander Keen" },
  { slug: "electric-lime", label: "Electric Lime" },
  { slug: "flambeau", label: "Flambeau" },
  { slug: "flambeau-inverse", label: "Flambeau Inverse" },
  { slug: "green-acres", label: "Green Acres" },
  { slug: "hacker", label: "Hacker" },
  { slug: "hawkeye", label: "Hawkeye" },
  { slug: "lava", label: "Lava" },
  { slug: "merica", label: "Merica" },
  { slug: "neon", label: "Neon" },
  { slug: "red-barn", label: "Red Barn" },
  { slug: "retrowave", label: "Retrowave" },
];

function applyTheme(slug: string): void {
  if (slug) {
    document.documentElement.dataset.theme = slug;
  } else {
    delete document.documentElement.dataset.theme;
  }
}

// Shown inside the desktop app's window, the page has no theme picker of its own:
// the window's header has one, and it posts its choice to the frame (remoteApp.ts)
// so the two never differ. Only the window's own page is listened to (its origin
// when the browser tells us, else just the parent window), and only a known slug
// is applied. Until the first message the theme saved on this server shows.
let followingShell = false;
let listening = false;

// Every theme picker on the page (the header's and the System sheet's) shows
// the same choice.
const pickers = new Set<HTMLSelectElement>();

function followShellTheme(): void {
  if (listening) return;
  listening = true;
  const shellOrigin = window.location.ancestorOrigins?.[0];
  window.addEventListener("message", (e: MessageEvent) => {
    if (e.source !== window.parent || (shellOrigin !== undefined && e.origin !== shellOrigin)) return;
    const data = e.data as { type?: unknown; theme?: unknown } | null;
    if (!data || data.type !== THEME_MESSAGE || typeof data.theme !== "string") return;
    const slug = data.theme;
    if (!THEMES.some((t) => t.slug === slug)) return;
    followingShell = true;
    applyTheme(slug);
  });
}

// A plain <select> in the header — deliberately not a custom dropdown
// widget, so it inherits native OS styling/keyboard behavior for free and
// stays consistent with every other <select> in the app (see style.css's
// shared `select` rule).
export function createThemeSwitcher(): HTMLElement {
  const select = document.createElement("select");
  select.setAttribute("aria-label", "Theme");
  for (const theme of THEMES) {
    const opt = document.createElement("option");
    opt.value = theme.slug;
    opt.textContent = theme.label;
    select.appendChild(opt);
  }

  select.onchange = () => {
    applyTheme(select.value);
    for (const other of pickers) other.value = select.value;
    void setTheme(select.value);
  };
  pickers.add(select);

  select.classList.add("theme-select");
  if (IS_FRAMED) followShellTheme();

  void loadSettings().then((s) => {
    select.value = s.theme;
    if (!followingShell) applyTheme(s.theme);
  });

  return select;
}
