// The tree of files beside the terminals, of a project or of a Mac, and a box to
// open a file by a part of its name.

// source gives access to the files of a place: { key, place, root, list, load,
// save, folder, rename, remove, bytes, address }. Paths of a project are relative, those of a Mac full.
export function source(at, { project, mac, macPlace }) {
  if (at.mac) {
    return {
      key: at.id, place: at.id, mac: true,
      list: (dir) => mac(at.host, "List", dir),
      load: (path) => mac(at.host, "Load", path),
      save: (path, text, version) => mac(at.host, "Save", path, text, version),
      folder: (path) => mac(at.host, "NewFolder", path),
      rename: (path, name) => mac(at.host, "Rename", path, name),
      remove: (path) => mac(at.host, "Delete", path),
      bytes: (path) => mac(at.host, "Bytes", path),
      address: (path) => path,
    };
  }
  const { id, project: name } = at;
  const root = name ? `/projects/${name}` : "/root";
  return {
    key: `${id}/${name}`, place: id, root,
    list: async (dir) => ({ path: dir, entries: await project("Files", id, name, dir) }),
    load: (path) => project("Load", id, name, path),
    save: (path, text, version) => project("Save", id, name, path, text, version),
    folder: (path) => project("NewFolder", id, name, path),
    rename: (path, to) => project("Rename", id, name, path, to),
    remove: (path) => project("Delete", id, name, path),
    bytes: (path) => project("Bytes", id, name, path),
    names: name ? () => project("Names", id, name) : null,
    address: (path) => (path.startsWith("/") ? path : `${root}/${path}`),
  };
}

const join = (dir, name) => (!dir ? name : dir.endsWith("/") ? dir + name : `${dir}/${name}`);
// quoted is a path as a shell takes it.
export const quoted = (path) => (/^[\w@%+=:,./-]+$/.test(path) ? path : `'${path.replaceAll("'", `'\\''`)}'`);

export function tree(list, { element, icon, mark, popUp, copy, open, paste, gone, renamed, say, reason }) {
  let from = null; // the source that is shown
  let root = "";
  let expanded = new Set();
  let changes = new Map(); // paths and their git status
  const hidden = () => localStorage.getItem("hidden-files") === "show";

  // ask forgets an answer that comes too late, after another place was selected.
  const ask = async (dir) => {
    const before = from;
    const answer = await before.list(dir);
    if (before !== from) throw null;
    return answer;
  };

  const menu = (button, dir, path) => {
    button.oncontextmenu = (event) => {
      event.preventDefault();
      event.stopPropagation();
      const full = from.address(path);
      popUp([
        ...news(dir),
        ...(path ? [["Paste Path in Terminal", "shell", () => paste(quoted(full))]] : []),
        ["Copy Path", "copy", () => copy(full)],
        ...(path && path !== full ? [["Copy Relative Path", "copy", () => copy(path)]] : []),
        ...(from.mac ? [[hidden() ? "Hide Hidden Files" : "Show Hidden Files", "file", () => { localStorage.setItem("hidden-files", hidden() ? "" : "show"); refresh(); }]] : []),
        ...(path ? [["Rename…", "edit", () => rename(path, button)]] : []),
        ...(path ? [[from.mac ? "Move to Trash" : "Delete…", "trash", () => remove(path, event)]] : []),
      ], event);
    };
  };
  const news = (dir) => [["New File…", "file", () => create(dir)], ["New Folder…", "folder", () => create(dir, true)]];

  // remove asks first in a workspace, which has no trash.
  function remove(path, at) {
    const source = from;
    const go = async () => {
      try {
        await source.remove(path);
        gone(source, path);
      } catch (error) { say(reason(error)); }
      refresh();
    };
    if (source.mac) return go();
    popUp([[`Delete “${path.split("/").pop()}” for good`, "trash", go], ["Keep It", "close", () => {}]], at);
  }

  // create asks for a name in the place where the file or folder will be.
  async function create(dir, folder = false) {
    dir ||= root;
    if (dir !== root && !expanded.has(dir)) { expanded.add(dir); await refresh(); }
    const inside = dir === root ? list : [...list.querySelectorAll("ul")].find((ul) => ul.dataset.dir === dir);
    if (!inside) return;
    const li = element("li");
    inside.prepend(li);
    const source = from;
    askName(li, `Name of the new ${folder ? "folder" : "file"}`, () => li.remove(), async (name, end) => {
      const path = join(dir, name);
      await (folder ? source.folder(path) : source.save(path, "", ""));
      end();
      if (folder) expanded.add(path);
      refresh();
      if (!folder) open(source, path, { edit: true });
    });
  }

  // rename asks for another name in the row of the file or folder.
  function rename(path, button) {
    const li = button.closest("li");
    const old = path.split("/").pop();
    const source = from;
    button.hidden = true;
    const done = () => { button.hidden = false; };
    const input = askName(li, `New name of ${old}`, done, async (name, end) => {
      if (name === old) return end();
      await source.rename(path, name);
      end();
      const to = path.slice(0, path.length - old.length) + name;
      expanded = new Set([...expanded].map((p) => (p === path || p.startsWith(path + "/") ? to + p.slice(path.length) : p)));
      renamed(source, path, to);
      refresh();
    });
    input.value = old;
    const dot = old.lastIndexOf(".");
    input.setSelectionRange(0, dot > 0 && !button.hasAttribute("aria-expanded") ? dot : old.length);
  }

  // askName puts a field first in li. use gets the name, and what ends the asking.
  function askName(li, label, after, use) {
    const input = element("input");
    input.placeholder = label;
    input.setAttribute("aria-label", label);
    input.spellcheck = false;
    li.classList.add("naming");
    // The note under the panel would go with its next refresh.
    const trouble = element("small", "bad");
    trouble.setAttribute("role", "alert");
    li.prepend(input, trouble);
    input.oninput = () => { trouble.textContent = ""; };
    input.focus();
    const end = () => {
      if (!input.onblur) return;
      input.onblur = null;
      input.remove();
      trouble.remove();
      li.classList.remove("naming");
      after();
    };
    input.onblur = end;
    input.onkeydown = async (event) => {
      event.stopPropagation();
      if (event.key === "Escape") return end();
      if (event.key !== "Enter" || !input.value.trim()) return;
      try { await use(input.value.trim(), end); } catch (error) { trouble.textContent = reason(error).replace(/^./, (c) => c.toUpperCase()); }
    };
    return input;
  }

  async function rows(dir, depth) {
    const { path: real, entries } = await ask(dir);
    if (depth === 0) root = real;
    dir = real;
    const shown = from.mac && !hidden() ? entries.filter((e) => !e.name.startsWith(".") && !e.hidden) : entries;
    return Promise.all(shown.map(async (entry) => {
      const path = join(dir, entry.name);
      const li = element("li");
      const button = element("button");
      button.style.paddingLeft = `${8 + depth * 14}px`;
      button.title = path;
      const name = element("span", "name", entry.name);
      menu(button, entry.dir ? path : dir, path);
      button.draggable = true;
      button.ondragstart = (event) => event.dataTransfer.setData("text/plain", quoted(from.address(path)));
      button.onkeydown = (event) => { if (event.key === "F2") { event.preventDefault(); rename(path, button); } };
      li.append(button);
      if (!entry.dir) {
        button.append(element("span", "twist"), icon("file"), name);
        const status = changes.get(path);
        if (status) { button.append(mark(status)); name.classList.add(status); }
        const source = from;
        button.onclick = () => open(source, path);
        return li;
      }
      const twist = icon("chevron");
      twist.classList.add("twist");
      button.append(twist, icon("folder"), name);
      if ([...changes.keys()].some((f) => f.startsWith(path + "/"))) name.classList.add("M");
      button.setAttribute("aria-expanded", expanded.has(path));
      const inner = element("ul");
      inner.dataset.dir = path;
      if (expanded.has(path)) {
        try { inner.append(...await rows(path, depth + 1)); } catch (error) {
          if (!error) throw error;
          expanded.delete(path); // the folder is gone
          button.setAttribute("aria-expanded", "false");
        }
      }
      li.append(inner);
      button.onclick = async () => {
        const opens = !expanded.delete(path);
        button.setAttribute("aria-expanded", opens);
        if (!opens) return inner.replaceChildren();
        expanded.add(path);
        try { inner.replaceChildren(...await rows(path, depth + 1)); } catch (error) { if (error) say(reason(error)); }
      };
      return li;
    }));
  }

  async function refresh() {
    if (!from) return;
    const now = await rows(root, 0);
    if (list.querySelector(".naming")) return; // somebody types a name
    const focus = list.contains(document.activeElement) ? document.activeElement.title : "";
    list.replaceChildren(...now);
    if (focus) [...list.querySelectorAll("button")].find((b) => b.title === focus)?.focus({ preventScroll: true });
  }

  return {
    get root() { return root; },
    // show changes to another place, or to another folder of a Mac.
    show(next, dir = "") {
      if (next?.key !== from?.key) { expanded = new Set(); changes = new Map(); list.replaceChildren(); }
      from = next;
      root = dir;
    },
    git(files) { changes = new Map((files ?? []).map((f) => [f.path, f.status])); },
    refresh, news: () => news(root), menu,
  };
}

// score is higher for a name that fits better, or 0 if it does not. The letters
// have to come in this order; those in the name and at the start of words count.
export function score(path, typed) {
  const text = path.toLowerCase();
  const name = text.lastIndexOf("/") + 1;
  let total = 1;
  let at = -1;
  for (let i = 0; i < typed.length; i++) {
    const letter = typed[i];
    let next = text.indexOf(letter, at + 1);
    if (next < 0) return 0;
    // Prefer one in the file's name, if the rest fits after it too.
    if (at < name && next < name) {
      const later = text.indexOf(letter, name);
      if (later >= 0 && rest(text, typed.slice(i), later)) next = later;
    }
    total += next === at + 1 ? 6 : /[/._\s-]/.test(text[next - 1] ?? "/") ? 5 : 1;
    if (next >= name) total += 2;
    at = next;
  }
  if (text.slice(name).startsWith(typed)) total += 20;
  else if (text.slice(name).includes(typed)) total += 10;
  return total + 1 / (path.length + 1);
}
function rest(text, letters, at) {
  for (const letter of letters) {
    at = text.indexOf(letter, at);
    if (at < 0) return false;
    at++;
  }
  return true;
}

// quickOpen is the box of ⌘P.
export function quickOpen(dialog, { element, icon, open, reason, cover, uncover }) {
  const input = dialog.querySelector("input");
  const list = dialog.querySelector("ul");
  const note = dialog.querySelector(".note");
  let names = [];
  let from = null;
  let at = 0;
  const recent = new Map(); // of each place, the files that were opened, newest first
  const draw = () => {
    const typed = input.value.toLowerCase().replaceAll(" ", "");
    const last = recent.get(from.key) ?? [];
    const best = typed
      ? names.map((n) => [score(n, typed), n]).filter(([s]) => s).sort((a, b) => b[0] - a[0]).slice(0, 50).map(([, n]) => n)
      : [...last.filter((n) => names.includes(n)), ...names.filter((n) => !last.includes(n))].slice(0, 50);
    at = 0;
    note.hidden = best.length > 0;
    if (names.length) note.textContent = "No file fits.";
    list.replaceChildren(...best.map((path) => {
      const li = element("li");
      li.setAttribute("role", "option");
      li.dataset.path = path;
      const slash = path.lastIndexOf("/") + 1;
      li.append(icon("file"), element("span", "name", path.slice(slash)), element("small", "", path.slice(0, Math.max(slash - 1, 0))));
      li.onclick = () => pick(path);
      return li;
    }));
    move(0);
  };
  const move = (step) => {
    const all = [...list.children];
    if (!all.length) return;
    at = (at + step + all.length) % all.length;
    all.forEach((li, i) => li.setAttribute("aria-selected", i === at));
    all[at].scrollIntoView({ block: "nearest" });
  };
  const pick = (path) => {
    recent.set(from.key, [path, ...(recent.get(from.key) ?? []).filter((n) => n !== path)].slice(0, 20));
    dialog.close();
    open(from, path);
  };
  input.oninput = draw;
  input.onkeydown = (event) => {
    if (event.key === "ArrowDown") move(1);
    else if (event.key === "ArrowUp") move(-1);
    else if (event.key === "Enter") { const li = list.children[at]; if (li) pick(li.dataset.path); } else return;
    event.preventDefault();
  };
  dialog.onclose = uncover;
  dialog.onclick = (event) => { if (event.target === dialog) dialog.close(); };
  return async (source) => {
    if (dialog.open || !source?.names) return;
    from = source;
    names = [];
    input.value = "";
    note.textContent = "Looking…";
    cover();
    dialog.showModal();
    draw();
    try {
      const got = await source.names();
      if (from === source) { names = got; draw(); }
    } catch (error) { note.hidden = false; note.textContent = reason(error); }
  };
}
