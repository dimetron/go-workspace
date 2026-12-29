// A screen with a list of its sections at the left, which shows one of them at
// a time, and tabs, which do the same inside a section.

export function sheets(screen, { element, icon }) {
  const nav = element("nav", "sections");
  nav.setAttribute("aria-label", "Sections");
  const body = element("div", "sheet");
  const all = new Map();
  let at = "";
  const show = (name) => {
    if (!all.get(name) || all.get(name).button.hidden) name = [...all].find(([, s]) => !s.button.hidden)[0];
    if (at !== name) body.scrollTop = 0;
    at = name;
    for (const [n, s] of all) {
      s.section.hidden = n !== name;
      if (n === name) s.button.setAttribute("aria-current", "true");
      else s.button.removeAttribute("aria-current");
    }
  };
  for (const section of [...screen.children]) {
    const { sheet, title, icon: symbol } = section.dataset;
    const button = element("button");
    const text = element("span", "text");
    const hint = element("small");
    text.append(element("span", "", title), hint);
    button.append(icon(symbol), text);
    button.type = "button";
    button.onclick = () => show(sheet);
    all.set(sheet, { section, button, hint });
    nav.append(button);
    body.append(section);
  }
  nav.onkeydown = (event) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const shown = [...nav.children].filter((b) => !b.hidden);
    shown[(shown.indexOf(document.activeElement) + step + shown.length) % shown.length].focus();
  };
  screen.append(nav, body);
  show("");
  return {
    show,
    // hint puts a few words below the name of a section. on lights its icon.
    hint(name, text, on = false) {
      all.get(name).hint.textContent = text;
      all.get(name).button.classList.toggle("lit", on);
    },
    offer(name, offered) {
      if (all.get(name).button.hidden === !offered) return;
      all.get(name).button.hidden = !offered;
      show(at);
    },
  };
}

// tabs fills the .tabs of a box with one button for each of its [data-tab].
export function tabs(box, { element, changed = () => {} }) {
  const bar = box.querySelector(".tabs");
  const panels = new Map([...box.querySelectorAll("[data-tab]")].map((p) => [p.dataset.tab, p]));
  const buttons = new Map();
  const offered = new Set(panels.keys());
  let at = [...offered][0];
  let seen = "";
  const draw = () => {
    const now = offered.has(at) ? at : [...panels.keys()].find((n) => offered.has(n)) ?? "";
    bar.hidden = offered.size < 2;
    for (const [n, panel] of panels) {
      panel.hidden = n !== now;
      buttons.get(n).hidden = !offered.has(n);
      buttons.get(n).setAttribute("aria-selected", n === now);
      buttons.get(n).tabIndex = n === now ? 0 : -1;
    }
    if (seen !== now) changed((seen = now));
  };
  const show = (name) => { at = name; draw(); };
  bar.setAttribute("role", "tablist");
  for (const [n, panel] of panels) {
    const button = element("button", "", panel.dataset.title);
    button.type = "button";
    button.setAttribute("role", "tab");
    button.onclick = () => show(n);
    button.onkeydown = (event) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (!step) return;
      const names = [...panels.keys()].filter((x) => offered.has(x));
      const next = names[(names.indexOf(n) + step + names.length) % names.length];
      show(next);
      buttons.get(next).focus();
    };
    buttons.set(n, button);
    bar.append(button);
  }
  draw();
  return {
    show,
    shown: () => seen,
    offer(name, on) { if (on !== offered.has(name)) { if (on) offered.add(name); else offered.delete(name); draw(); } },
  };
}
