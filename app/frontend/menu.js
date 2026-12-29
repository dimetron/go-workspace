// A small menu at a place in the window, for a right click or a … button.

let close = () => {};

// openMenu shows items, which are [label, icon, action], and calls closed at the end.
export function openMenu(items, { x, y }, { element, icon, closed = () => {} }) {
  close();
  const before = document.activeElement;
  const menu = element("div", "menu");
  menu.setAttribute("role", "menu");
  const end = () => {
    menu.remove();
    removeEventListener("pointerdown", outside, true);
    removeEventListener("blur", end);
    removeEventListener("resize", end);
    removeEventListener("wheel", end);
    close = () => {};
    closed();
  };
  const outside = (event) => { if (!menu.contains(event.target)) end(); };
  menu.append(...items.map(([label, symbol, action]) => {
    const button = element("button");
    button.type = "button";
    button.setAttribute("role", "menuitem");
    button.append(icon(symbol), element("span", "", label));
    button.onclick = () => { end(); before?.focus?.({ preventScroll: true }); action(); };
    return button;
  }));
  menu.onkeydown = (event) => {
    const all = [...menu.children];
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (step) all[(all.indexOf(document.activeElement) + step + all.length) % all.length].focus();
    else if (event.key === "Escape" || event.key === "Tab") { end(); before?.focus?.(); } else return;
    event.preventDefault();
    event.stopPropagation();
  };
  document.body.append(menu);
  const { width, height } = menu.getBoundingClientRect();
  menu.style.left = `${Math.max(6, Math.min(x, innerWidth - width - 6))}px`;
  menu.style.top = `${Math.max(6, Math.min(y, innerHeight - height - 6))}px`;
  close = end;
  addEventListener("pointerdown", outside, true);
  addEventListener("blur", end);
  addEventListener("resize", end);
  addEventListener("wheel", end);
  menu.firstChild.focus();
}
