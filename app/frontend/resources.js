// The screen that shows what the workspaces take from this Mac, and the
// snapshots, which cost only what has changed since.

const units = ["B", "KB", "MB", "GB", "TB"];
export function bytes(n) {
  let u = 0;
  while (n >= 999.5 && u < units.length - 1) { n /= 1000; u++; }
  return `${u && n < 9.95 ? n.toFixed(1) : Math.round(n)} ${units[u]}`;
}

// Squarified treemap (Bruls, Huizing, van Wijk): rows of tiles that stay as
// close to squares as they can. items must be sorted, the largest first.
export function squarify(items, box) {
  const placed = [];
  let { x, y, w, h } = box;
  let left = items.reduce((sum, i) => sum + i.size, 0);
  for (let i = 0; i < items.length && left > 0 && w > 0 && h > 0;) {
    const side = Math.min(w, h);
    const scale = (w * h) / left;
    const worst = (sum, max, min) => Math.max((side * side * max) / (sum * sum), (sum * sum) / (side * side * min));
    let sum = 0;
    let n = i;
    let best = Infinity;
    for (; n < items.length; n++) {
      const ratio = worst((sum + items[n].size) * scale, items[i].size * scale, items[n].size * scale);
      if (ratio > best) break;
      best = ratio;
      sum += items[n].size;
    }
    const depth = (sum * scale) / side;
    let at = 0;
    for (const item of items.slice(i, n)) {
      const length = (item.size * scale) / depth;
      placed.push([item, w >= h ? { x, y: y + at, w: depth, h: length } : { x: x + at, y, w: length, h: depth }]);
      at += length;
    }
    if (w >= h) { x += depth; w -= depth; } else { y += depth; h -= depth; }
    left -= sum;
    i = n;
  }
  return placed;
}

const kinds = { projects: "Projects", home: "Home folder", docker: "Docker", k3s: "k3s", registry: "Registry", packages: "Packages", snapshots: "Snapshots", system: "Linux system" };

export function resources({ call, on, several, hint, element, iconButton, sure, reason, workspaces, current, isShown, added, titled }) {
  const $ = (id) => document.getElementById(id);
  const map = $("map");
  let disk = null;
  let chosen = []; // the path of names from the top to the selected block
  let use = null;

  // --- processor and memory ---

  const load = (u) => `${Math.round(u.cpu)}% CPU`;
  const fill = (id, part) => {
    const track = $(id).querySelector(".track");
    track.firstChild.style.width = `${Math.min(100, Math.max(part * 100, .5))}%`;
    track.classList.toggle("warm", part > .85);
  };

  // list fills one of the lists: the rows are sorted, the largest first, and
  // the bars are relative to the whole.
  function list(id, rows, whole, show) {
    $(id).querySelector("ol").replaceChildren(...rows.sort((a, b) => b.value - a.value).map((r) => {
      const li = element("li");
      const name = element("b", "", r.name);
      name.title = r.title ?? r.name;
      if (r.detail) name.append(element("small", "", ` ${r.detail}`));
      const track = element("i", "track");
      track.append(element("i"));
      track.firstChild.style.width = `${Math.min(100, Math.max(100 * r.value / whole, .5))}%`;
      li.append(name, element("span", "", show(r.value)), track);
      return li;
    }));
  }

  const kindNames = { workspace: "workspace", terminal: "terminal", command: "command", helper: "helper", app: "app" };
  async function measure() {
    if (document.hidden) return;
    try {
      use = await call("Resources");
    } catch (error) { // the next one may work
      $("usage").querySelector("span").textContent = "No figures";
      $("usage").title = reason(error);
      for (const id of ["list-cpu", "list-memory"]) $(id).querySelector(".note").textContent = reason(error);
      return;
    }
    const names = new Map(workspaces.map((w) => [w.id, w.name]));
    const rows = [...use.each.map((u) => [names.get(u.workspace) ?? u.workspace, u]), ["This app", use.app]];
    $("usage").querySelector("span").textContent = `${load(use.all)} · ${bytes(use.all.memory)}`;
    $("usage").title = `${rows.map(([name, u]) => `${name}: ${load(u)}, ${bytes(u.memory)}`).join("\n")}\n100% CPU is one of ${use.cores} cores.`;
    if (!isShown()) return;

    const capacity = 100 * use.cores;
    $("sum-cpu").querySelector(".big").textContent = `${Math.round(use.all.cpu)}%`;
    $("sum-cpu").querySelector(".note").textContent = `of ${capacity}% (${use.cores} cores). Workspaces ${Math.round(use.all.cpu - use.app.cpu)}%, the app and its helpers ${Math.round(use.app.cpu)}%.`;
    fill("sum-cpu", use.all.cpu / capacity);
    $("sum-memory").querySelector(".big").textContent = bytes(use.all.memory);
    $("sum-memory").querySelector(".note").textContent = `of ${bytes(use.total)} in this Mac. Workspaces ${bytes(use.all.memory - use.app.memory)}, the app and its helpers ${bytes(use.app.memory)}.`;
    fill("sum-memory", use.all.memory / use.total);
    drawDiskSummary();

    // One row for each process. A helper shows the workspace it belongs to.
    const items = (use.items ?? []).map((i) => ({
      ...i,
      detail: [kindNames[i.kind] ?? "", i.kind === "workspace" || i.kind === "app" ? "" : names.get(i.workspace) ?? "", `pid ${i.pid}`].filter(Boolean).join(" · "),
    }));
    list("list-cpu", items.map((i) => ({ ...i, value: i.cpu })), capacity, (v) => `${v.toFixed(v < 10 ? 1 : 0)}%`);
    list("list-memory", items.map((i) => ({ ...i, value: i.memory })), use.total, bytes);
    for (const id of ["list-cpu", "list-memory"]) $(id).querySelector(".note").textContent = `100% CPU is one of ${use.cores} cores, counted like Activity Monitor. The bars show a share of all ${use.cores} cores and of the ${bytes(use.total)} of this Mac. The web view of the window counts separately in macOS.`;
  }
  setInterval(measure, 2000);
  measure();

  // drawMemory says what the memory is for. Every page counts once here.
  const memoryKinds = {
    linux: ["Linux programs", "What runs in the workspace"],
    kernel: ["gVisor", "The Linux kernel of the workspace, with its file cache"],
    workspace: ["Linux and gVisor", "Restart the workspace to see them apart"],
    helpers: ["Go helpers", "Terminals and commands"],
    app: ["Go app", "This app, without the web view of its window"],
  };
  async function drawMemory() {
    if (document.hidden || !isShown() || $("list-memory").hidden) return;
    let rows = [];
    try {
      rows = await call("MemoryUse");
    } catch { /* the list below says what is wrong */ }
    $("memory-table").hidden = !rows.length;
    const line = (name, detail, r) => {
      const tr = element("tr");
      const head = element("th", "", name);
      head.scope = "row";
      if (detail) head.append(element("small", "", ` ${detail}`));
      tr.append(head, ...[r.ram, r.compressed, r.ram + r.compressed].map((n) => element("td", "", bytes(n))));
      return tr;
    };
    const names = new Map(workspaces.map((w) => [w.id, w.name]));
    $("memory-table").tBodies[0].replaceChildren(...rows.map((r) => {
      const [name, what] = memoryKinds[r.kind];
      const whose = r.workspace ? names.get(r.workspace) ?? r.workspace : r.kind === "helpers" ? `${r.count} ${r.count === 1 ? "process" : "processes"}` : "";
      const tr = line(name, whose, r);
      tr.title = what;
      return tr;
    }));
    const sum = (key) => rows.reduce((n, r) => n + r[key], 0);
    $("memory-table").tFoot.replaceChildren(line("All", "", { ram: sum("ram"), compressed: sum("compressed") }));
    $("memory-table").title = "Compressed memory is shown by its size before compression. Some of it can be in the swap file. Activity Monitor counts the memory of a workspace twice.";
  }
  setInterval(drawMemory, 5000);

  // --- disk ---

  let asking = 0;
  async function scan() {
    const mine = ++asking;
    $("disk-progress").hidden = false;
    try {
      const answer = await call("Disk");
      if (mine !== asking) return;
      disk = answer;
      $("disk-note").textContent = "";
    } catch (error) {
      if (mine === asking) $("disk-note").textContent = reason(error);
    }
    if (mine !== asking) return;
    $("disk-progress").hidden = true;
    draw();
  }

  // drawDiskSummary shows the disk use that was measured last. The disk is not
  // measured here: scan does that when the screen opens, and on request.
  function drawDiskSummary() {
    const card = $("sum-disk");
    if (!disk) {
      card.querySelector(".big").textContent = "…";
      card.querySelector(".note").textContent = "Measuring.";
      return;
    }
    card.querySelector(".big").textContent = bytes(disk.all.size);
    card.querySelector(".note").textContent = `used by go-workspace. ${bytes(disk.free)} free of ${bytes(disk.total)} on this Mac.`;
    fill("sum-disk", (disk.total - disk.free) / disk.total);
  }

  // path returns the blocks from the top to the selected one.
  function path() {
    const list = [disk.all];
    for (const name of chosen) {
      const next = list.at(-1).parts?.find((p) => p.name === name);
      if (!next) break;
      list.push(next);
    }
    return list;
  }

  function choose(names, focus) {
    chosen = names;
    draw();
    if (focus) map.querySelector("[aria-pressed=true]")?.focus();
  }

  function draw() {
    if (!disk || !isShown()) return;
    const known = path();
    chosen = known.slice(1).map((b) => b.name);
    const on = chosen.join("/");
    drawDiskSummary();
    $("free").textContent = `${bytes(disk.free)} free`;
    $("used").textContent = `of ${bytes(disk.total)} on this Mac`;
    const [ours, others] = $("disk-bar").children;
    ours.style.width = `${Math.max(100 * disk.all.size / disk.total, .4)}%`;
    others.style.width = `${Math.max(0, 100 * (disk.total - disk.free - disk.all.size) / disk.total)}%`;

    const box = { x: 0, y: 0, w: map.clientWidth, h: map.clientHeight };
    const tiles = [];
    const place = (parts, box, names, depth) => {
      for (const [b, at] of squarify(parts, box)) {
        const gap = depth === 0 ? 3 : 1;
        const inner = { x: at.x + gap, y: at.y + gap, w: at.w - 2 * gap, h: at.h - 2 * gap };
        if (inner.w < 3 || inner.h < 3) continue;
        const here = [...names, b.name];
        const tile = element("button", `tile depth${depth}`);
        tile.type = "button";
        if (b.kind) tile.dataset.kind = b.kind;
        tile.classList.toggle("cleanable", Boolean(b.clean) && !b.parts);
        tile.setAttribute("aria-label", `${here.join(", ")}: ${bytes(b.size)}`);
        tile.setAttribute("aria-pressed", here.join("/") === on);
        tile.title = `${here.join(" › ")}: ${bytes(b.size)}`;
        Object.assign(tile.style, { left: `${inner.x}px`, top: `${inner.y}px`, width: `${inner.w}px`, height: `${inner.h}px` });
        if (inner.w > 44 && inner.h > 20) {
          tile.append(element("b", "", b.name));
          if (inner.w > 110 || inner.h > 38) tile.append(element("span", "", bytes(b.size)));
        }
        tile.onclick = () => choose(here.join("/") === on ? names : here, true);
        tiles.push(tile);
        if (b.parts?.length && inner.w > 60 && inner.h > 50) {
          place(b.parts, { x: inner.x + 3, y: inner.y + 22, w: inner.w - 6, h: inner.h - 25 }, here, depth + 1);
        }
      }
    };
    const refocus = map.contains(document.activeElement);
    place(disk.all.parts ?? [], box, [], 0);
    map.replaceChildren(...tiles);
    if (refocus) map.querySelector("[aria-pressed=true]")?.focus();
    const seen = new Set();
    const gather = (b) => { seen.add(b.kind); b.parts?.forEach(gather); };
    gather(disk.all);
    $("legend").replaceChildren(...Object.entries(kinds).filter(([kind]) => seen.has(kind)).map(([kind, name]) => {
      const li = element("li", "", name);
      li.dataset.kind = kind;
      return li;
    }));
    describe(known);
  }

  function describe(known) {
    if ($("block").querySelector(".sure")) return; // somebody is about to answer
    const b = known.at(-1);
    const w = workspaces.find((w) => w.id === b.workspace);
    const items = [];
    if (known.length > 1) {
      const up = element("button", "link", known.length > 2 ? known.slice(1, -1).map((p) => p.name).join(" › ") : "Everything");
      up.onclick = () => choose(chosen.slice(0, -1));
      items.push(up);
    }
    items.push(element("h2", "", known.length > 1 ? b.name : "All of go-workspace"), element("p", "size", bytes(b.size)));
    if (known.length > 1) items.push(element("p", "note", `${Math.round(100 * b.size / disk.all.size)}% of what the app stores`));
    if (b.note) items.push(element("p", "note", b.note));
    if (w && w.status.state !== "running" && !b.parts && b.kind !== "snapshots") items.push(element("p", "note", `Start ${w.name} to see what is inside.`));
    if (b.name === "Images and containers" && !b.parts) items.push(element("p", "note", "Start Docker to see what is inside, and to delete its build cache."));
    const offer = action(b, w);
    if (offer) items.push(offer);
    if (b.parts?.length) {
      const list = element("ul");
      for (const p of b.parts.slice(0, 12)) {
        const pick = element("button", "part");
        if (p.kind) pick.dataset.kind = p.kind;
        pick.append(element("span", "", p.name), element("span", "", bytes(p.size)));
        pick.onclick = () => choose([...chosen, p.name]);
        const li = element("li");
        li.append(pick);
        list.append(li);
      }
      if (b.parts.length > 12) list.append(element("li", "note", `and ${b.parts.length - 12} smaller ones`));
      items.push(list);
    }
    $("block").replaceChildren(...items);
  }

  // action returns a button that frees the space of a block, if there is one.
  function action(b, w) {
    const text = { "build-cache": "Delete the build cache", "old-systems": "Delete older versions" }[b.clean] ?? (b.clean?.startsWith("snapshot:") ? "Delete this snapshot" : "");
    if (!text) return null;
    const button = element("button", "", text);
    sure(button, `Delete? ${b.clean === "build-cache" ? "The next build takes longer" : "It cannot be undone"}`, async () => {
      button.disabled = true;
      const before = disk.all.size;
      try {
        await call("CleanUp", b.workspace ?? "", b.clean);
        button.classList.remove("sure");
        await scan();
        $("disk-note").textContent = before > disk.all.size ? `Freed ${bytes(before - disk.all.size)}.` : "There was nothing to free.";
        drawSnapshots();
        measureSnapshots();
      } catch (error) {
        button.disabled = false;
        button.classList.remove("sure");
        button.replaceChildren(text);
        $("disk-note").textContent = reason(error);
      }
    });
    return button;
  }

  // The three figures at the top are the tabs of the screen.
  const parts = [["sum-cpu", "list-cpu"], ["sum-memory", "list-memory"], ["sum-disk", "disk"]];
  function open(tab) {
    for (const [t, panel] of parts) {
      $(t).setAttribute("aria-selected", t === tab);
      $(t).tabIndex = t === tab ? 0 : -1;
      $(panel).hidden = t !== tab;
    }
    if (tab === "sum-memory") drawMemory();
  }
  parts.forEach(([tab], i) => {
    $(tab).onclick = () => open(tab);
    $(tab).onkeydown = (event) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (!step) return;
      const next = parts[(i + step + parts.length) % parts.length][0];
      open(next);
      $(next).focus();
    };
  });
  open("sum-cpu");

  $("rescan").onclick = scan;
  new ResizeObserver(draw).observe(map);

  // --- snapshots of the selected workspace, and copies of it ---

  let space = null; // what the snapshots of that Mac hold, measured last
  let measured = ""; // which Mac that is

  const idOf = (each) => (measured ? `${measured}:${each.workspace}` : each.workspace);
  const nameOf = (id) => workspaces.find((w) => w.id === id)?.name ?? id;

  // measureSnapshots reads where the data is on the disk, which takes a moment.
  async function measureSnapshots() {
    const host = current()?.host ?? "";
    let answer = null;
    try {
      answer = await on(host, "SnapshotSpace");
    } catch { /* not connected, or an older app there */ }
    if (host !== (current()?.host ?? "")) return;
    space = answer;
    measured = host;
    drawSpace();
    if (current() && $("copies").offsetParent) drawSnapshots();
  }

  function drawSpace() {
    const w = current();
    $("snapshot-state").hidden = !space;
    if (!space || !w) { hint(""); $("snapshot-total").textContent = ""; return; }
    const mac = w.host ? `on ${w.host}` : "on this Mac";
    $("snapshot-state").querySelector("span").textContent = space.count ? `${several(space.count, "snapshot")} · ${bytes(space.size)}` : "No snapshots";
    $("snapshot-state").title = [`Snapshots ${mac}`, ...space.each.map((e) => `${nameOf(idOf(e))}: ${e.count}, ${bytes(e.size)}`)].join("\n");
    const mine = space.each.find((e) => idOf(e) === w.id);
    hint(mine ? `${mine.count} · ${bytes(mine.size)}` : "None");
    $("snapshot-total").textContent = [
      mine && `Deleting ${mine.count === 1 ? "it" : "all of them"} frees ${bytes(mine.size)}.`,
      space.count > (mine?.count ?? 0) && `All workspaces ${mac}: ${several(space.count, "snapshot")}, ${bytes(space.size)}.`,
    ].filter(Boolean).join(" ");
  }

  // holder is the workspace to show for the total: this one, if it has any.
  const holder = () => {
    const each = space?.each ?? [];
    const w = current();
    if (!each.length || each.some((e) => idOf(e) === w.id)) return w;
    return workspaces.find((o) => o.id === idOf(each.reduce((a, b) => (b.size > a.size ? b : a)))) ?? w;
  };
  setInterval(() => { if (!document.hidden) measureSnapshots(); }, 5 * 60_000);

  async function drawSnapshots() {
    const w = current();
    const held = space?.each.find((e) => idOf(e) === w.id)?.held ?? {};
    let list = [];
    try {
      list = await call("Snapshots", w.id);
    } catch (error) {
      $("snapshot-note").textContent = reason(error);
    }
    if (w !== current() || $("snapshots").querySelector(".sure")) return;
    $("snapshots").replaceChildren(...list.map((s) => {
      const li = element("li");
      const when = new Date(s.created).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
      const text = element("div", "text");
      text.append(element("span", "", s.name || "Without a name"), element("small", "", [
        when, s.live && "taken while running",
        held[s.id] > 1.1 * s.size && held[s.id] - s.size > 1e6 && `alone frees ${bytes(s.size)}`,
      ].filter(Boolean).join(" · ")));
      const size = element("b", "size", bytes(held[s.id] ?? s.size));
      size.title = "What it keeps that the workspace no longer has. Snapshots can share some of it, which is free only when all of these are deleted.";
      const restore = element("button", "", "Restore");
      sure(restore, "Replace the present data?", () => work(w, "Restoring…", async () => {
        await call("RestoreSnapshot", w.id, s.id);
        return "Restored. What was there before is now a snapshot too.";
      }));
      const remove = iconButton("trash", `Delete the snapshot ${s.name || when}`);
      sure(remove, "Delete?", () => work(w, "Deleting…", async () => { await call("DeleteSnapshot", w.id, s.id); return ""; }));
      li.append(text, size, restore, remove);
      return li;
    }));
  }

  async function work(w, doing, action) {
    const buttons = $("copies").querySelectorAll("button");
    for (const b of buttons) b.disabled = true;
    $("snapshot-note").classList.remove("bad");
    $("snapshot-note").textContent = doing;
    let text = "";
    let failed = false;
    try {
      text = await action();
    } catch (error) {
      text = reason(error);
      failed = true;
    }
    for (const b of buttons) { b.disabled = false; b.classList.remove("sure"); }
    if (w === current()) {
      $("snapshot-note").classList.toggle("bad", failed);
      $("snapshot-note").textContent = text;
    }
    drawSnapshots();
    measureSnapshots();
  }

  // They are not forms of their own, because they are inside one.
  const submit = (id, action) => {
    const box = $(id);
    const field = box.querySelector("input");
    const go = () => { const w = current(); work(w, "Copying…", () => action(w, field)); };
    box.querySelector("button").onclick = go;
    field.oninput = (event) => event.stopPropagation(); // it is not a setting
    field.onkeydown = (event) => {
      if (event.key !== "Enter") return;
      event.preventDefault();
      go();
    };
  };
  submit("take", async (w, field) => {
    await call("TakeSnapshot", w.id, field.value);
    field.value = "";
    return "Snapshot taken.";
  });
  submit("duplicate", async (w, field) => {
    const copy = await call("Duplicate", w.id, field.value);
    field.value = "";
    added(copy);
    return `Created ${copy.name}. It has the data of ${w.name}, but not the WiFi adapter.`;
  });

  return { show: () => { titled(); measure(); drawMemory(); draw(); scan(); }, workspace: () => { $("snapshot-note").textContent = ""; drawSpace(); drawSnapshots(); measureSnapshots(); }, measureSnapshots, holder };
}
