export interface TabDef {
  id: string;
  label: () => string;
  // When true the tab shows a pulsing dot (a script is running for it).
  busy?: () => boolean;
  el: HTMLElement;
  // Omit for "always visible". When it returns false, the tab's button and
  // content are both hidden — e.g. Deploy/Teardown before deploy.conf exists
  // yet, there's nothing sensible to deploy or tear down.
  visible?: () => boolean;
}

// A minimal tab bar + content switcher — labels are functions since e.g. the
// second tab's label changes between "Deploy" and "Teardown" depending on
// app state, not just which tab is active.
export function createTabs(
  tabs: TabDef[],
  getActive: () => string,
  setActive: (id: string) => void,
): { el: HTMLElement; render: () => void } {
  const el = document.createElement("div");
  el.className = "tabs-wrapper";

  const bar = document.createElement("div");
  bar.className = "tab-bar";
  bar.setAttribute("role", "tablist");
  const content = document.createElement("div");
  content.className = "tab-content";

  const buttons = new Map<string, HTMLButtonElement>();
  for (const tab of tabs) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "tab-button";
    btn.setAttribute("role", "tab");
    btn.onclick = () => {
      setActive(tab.id);
      render();
    };
    buttons.set(tab.id, btn);
    bar.appendChild(btn);
    content.appendChild(tab.el);
  }

  el.append(bar, content);

  function render() {
    let active = getActive();
    const isVisible = (tab: TabDef) => tab.visible?.() ?? true;

    // If the active tab just became hidden (e.g. deploy.conf hasn't loaded
    // yet), fall back to the first still-visible tab rather than showing
    // nothing. Deliberately does NOT persist the fallback via setActive:
    // selecting a game briefly has deployConfFound false while its config
    // loads, which hides the Deploy/Teardown tab — persisting the fallback
    // there would leave Config selected for every game the operator opens,
    // even though nothing was actually chosen. Rendering the fallback
    // without recording it means the preferred tab snaps back as soon as
    // it's available again.
    const activeTab = tabs.find((t) => t.id === active);
    if (activeTab && !isVisible(activeTab)) {
      const fallback = tabs.find(isVisible);
      if (fallback) active = fallback.id;
    }

    for (const tab of tabs) {
      const btn = buttons.get(tab.id)!;
      const visible = isVisible(tab);
      btn.style.display = visible ? "" : "none";
      btn.textContent = tab.label();
      if (tab.busy?.()) {
        const dot = document.createElement("span");
        dot.className = "busy-dot";
        btn.prepend(dot);
      }
      btn.classList.toggle("active", tab.id === active);
      btn.setAttribute("aria-selected", String(tab.id === active));
      tab.el.style.display = visible && tab.id === active ? "" : "none";
    }
  }

  render();
  return { el, render };
}
