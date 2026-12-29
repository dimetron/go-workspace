// The body of an async function. See Pick in tools.go.
globalThis.goWorkspacePick?.(""); // a second one ends the first
return await new Promise((resolve) => {
  const box = document.createElement("div");
  box.style.cssText = "all:initial;position:fixed;z-index:2147483647;pointer-events:none;border:2px solid #58b8a7;background:#58b8a733;border-radius:3px;display:none";
  const tag = document.createElement("div");
  tag.style.cssText = "all:initial;position:absolute;left:-2px;top:100%;margin-top:4px;padding:2px 6px;border-radius:3px;background:#14171c;color:#dfe4ea;font:11px/1.5 Menlo,monospace;white-space:nowrap";
  box.append(tag);
  document.documentElement.append(box);

  let over = null;
  const name = (e) => {
    let s = e.localName;
    if (e.id) return `${s}#${CSS.escape(e.id)}`;
    for (const c of [...e.classList].slice(0, 3)) s += "." + CSS.escape(c);
    return s;
  };
  // The shortest path that leads to this element only.
  const selector = (e) => {
    const parts = [];
    for (let at = e; at && at.nodeType === 1; at = at.parentElement) {
      let part = name(at);
      const same = at.parentElement ? [...at.parentElement.children].filter((o) => o.localName === at.localName) : [];
      if (!at.id && same.length > 1) part += `:nth-of-type(${same.indexOf(at) + 1})`;
      parts.unshift(part);
      const all = parts.join(" > ");
      try { if (document.querySelectorAll(all).length === 1) return all; } catch { /* go on */ }
    }
    return parts.join(" > ");
  };
  const describe = (e) => {
    const style = getComputedStyle(e);
    const r = e.getBoundingClientRect();
    const looks = ["display", "position", "color", "background-color", "font", "margin", "padding", "border", "border-radius", "gap"]
      .map((p) => [p, style.getPropertyValue(p)])
      .filter(([, v]) => v && !["none", "normal", "static", "0px", "rgba(0, 0, 0, 0)"].includes(v) && !/^0px none/.test(v));
    const html = e.outerHTML;
    return [
      `Page: ${location.href}`,
      `Element: ${selector(e)}`,
      `Size: ${Math.round(r.width)} x ${Math.round(r.height)}`,
      `Styles: ${looks.map(([p, v]) => `${p}: ${v}`).join("; ")}`,
      "HTML:",
      html.length > 4000 ? `${html.slice(0, 4000)}…` : html,
    ].join("\n");
  };
  const end = (text) => {
    delete globalThis.goWorkspacePick;
    for (const [event, f] of all) removeEventListener(event, f, true);
    box.remove();
    resolve(text);
  };
  const stop = (event) => { event.preventDefault(); event.stopImmediatePropagation(); };
  const all = [
    ["mousemove", (event) => {
      over = document.elementFromPoint(event.clientX, event.clientY);
      if (!over) return;
      const r = over.getBoundingClientRect();
      Object.assign(box.style, { display: "block", left: `${r.left - 2}px`, top: `${r.top - 2}px`, width: `${r.width}px`, height: `${r.height}px` });
      tag.textContent = `${name(over).slice(0, 80)}  ${Math.round(r.width)} x ${Math.round(r.height)}`;
    }],
    ["pointerdown", stop], ["mousedown", stop], ["pointerup", stop], ["mouseup", stop],
    ["click", (event) => { stop(event); end(over ? describe(over) : ""); }],
    ["keydown", (event) => { if (event.key === "Escape") { stop(event); end(""); } }],
  ];
  for (const [event, f] of all) addEventListener(event, f, true);
  globalThis.goWorkspacePick = end;
});
