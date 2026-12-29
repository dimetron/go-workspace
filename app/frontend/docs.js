// Tabs with a file: to read, to edit, or both side by side. Markdown and pages
// open as they look; pictures, PDFs and pages are shown by a native view.
import { render } from "./markdown.js";

const kinds = [
  [/\.(md|markdown|mdown|mkd|mdx)$/i, "markdown"],
  [/\.(html?|xhtml|svg)$/i, "page"],
  [/\.(png|jpe?g|gif|webp|avif|heic|bmp|ico|tiff?|pdf)$/i, "picture"],
];
export const kindOf = (path) => kinds.find(([names]) => names.test(path))?.[1] ?? "text";
const parent = (path) => path.slice(0, path.lastIndexOf("/") + 1);

// resolve follows a relative link from a file.
export function resolve(from, to) {
  const out = to.startsWith("/") ? [] : parent(from).split("/").slice(0, -1);
  for (const part of to.split("/")) {
    if (part === ".." && out.length && out.at(-1) !== "") out.pop();
    else if (part !== ".." && part !== "." && part) out.push(part);
  }
  return (from.startsWith("/") && out[0] !== "" ? "/" : "") + out.join("/");
}

const pictureTypes = { png: "png", jpg: "jpeg", jpeg: "jpeg", gif: "gif", webp: "webp", svg: "svg+xml", avif: "avif", bmp: "bmp", ico: "x-icon" };

export function docs({ element, addTab, select, find, active, nativeView, browse, reason }) {
  // open shows a file of a source, which is { key, load, save, bytes, address }.
  async function open(source, path, { edit = false } = {}) {
    let key = `file:${source.key}:${path}`;
    const there = find(key);
    if (there) { select(there); if (edit) there.mode("edit"); return; }
    const kind = kindOf(path);
    const box = document.getElementById("doc").content.firstElementChild.cloneNode(true);
    const get = (selector) => box.querySelector(selector);
    let name = path.split("/").pop();
    const tab = { box, key, path, dirty: false };
    addTab(tab, name, "file");
    tab.pick.title = path;
    get(".path").textContent = path;
    const viewer = get(".view");
    const modes = get(".modes");
    const isMarkdown = kind === "markdown";
    let draft = `draft:${key}`;
    let mode = kind === "text" || edit ? "edit" : "view";
    let code = null; // the editor
    let version = "";
    let crlf = false;
    let library;
    let native = null;
    let trouble = "";
    modes.hidden = kind === "text" || kind === "picture";

    const text = () => (code ? code.text : tab.text ?? "");
    const say = (words, ...buttons) => {
      get(".state").textContent = words;
      get(".choices").replaceChildren(...buttons.map(([label, action]) => { const b = element("button", "", label); b.onclick = action; return b; }));
    };
    const mark = () => {
      tab.label.textContent = tab.dirty ? `● ${name}` : name;
      get(".save").hidden = !tab.dirty;
    };
    const drawMarkdown = () => {
      const top = viewer.scrollTop;
      viewer.replaceChildren(render(text(), {
        ...library,
        link: (href) => {
          if (href.startsWith("#")) {
            const slug = decodeURIComponent(href.slice(1));
            [...viewer.querySelectorAll("[data-slug]")].find((h) => h.dataset.slug === slug)?.scrollIntoView();
          } else if (/^https?:/i.test(href)) browse(href);
          else if (!/^[a-z][a-z0-9+.-]*:/i.test(href)) open(source, resolve(path, decodeURIComponent(href.split(/[?#]/)[0])));
        },
        image: async (src) => {
          const file = resolve(path, decodeURIComponent(src.split(/[?#]/)[0]));
          const type = pictureTypes[file.split(".").pop().toLowerCase()];
          if (!type) throw new Error("not a picture");
          return `data:image/${type};base64,${await source.bytes(file)}`;
        },
      }));
      viewer.scrollTop = top;
    };
    let waiting = 0;
    const changed = () => {
      tab.dirty = text() !== tab.text;
      mark();
      if (!tab.dirty && !trouble && !tab.readOnly) say("");
      clearTimeout(waiting);
      waiting = setTimeout(() => {
        if (isMarkdown && mode === "both") drawMarkdown();
        // What was not saved is still there after a crash, or when the app quits.
        try {
          if (tab.dirty) localStorage.setItem(draft, JSON.stringify({ text: text(), version }));
          else localStorage.removeItem(draft);
        } catch { /* too large */ }
      }, 200);
    };
    const settle = (loaded) => {
      version = loaded.version;
      crlf = /\r\n/.test(loaded.text) && !/(^|[^\r])\n/.test(loaded.text);
      tab.text = crlf ? loaded.text.replaceAll("\r\n", "\n") : loaded.text;
    };
    // theirs takes over the file as it is now on the disk.
    const theirs = (loaded) => {
      settle(loaded);
      trouble = "";
      say("");
      if (code) code.text = tab.text;
      changed();
      if (isMarkdown) drawMarkdown();
      native?.reload();
    };
    const conflict = (loaded) => {
      if (trouble === loaded.version) return;
      trouble = loaded.version;
      say("Changed on the disk too.", ["Use that", () => theirs(loaded)], ["Keep mine", () => { version = loaded.version; trouble = ""; tab.save(); }]);
    };
    let saving = false;
    tab.save = async () => {
      if (!tab.dirty || saving) return;
      saving = true;
      const now = text();
      try {
        version = await source.save(path, crlf ? now.replaceAll("\n", "\r\n") : now, version);
        tab.text = now;
        say("");
        changed();
        native?.reload();
      } catch (error) {
        const loaded = await source.load(path).catch(() => null);
        if (loaded && loaded.version !== version) conflict(loaded);
        else say(reason(error));
      }
      saving = false;
    };
    get(".save").onclick = () => tab.save();
    tab.check = async () => { // whether a program has changed it
      if (kind === "picture" || saving || !version) return;
      const loaded = await source.load(path).catch(() => null);
      if (!loaded || saving || loaded.version === version || !find(key)) return;
      if (tab.dirty) conflict(loaded);
      else theirs(loaded);
    };
    const edits = () => mode !== "view" && kind !== "picture";
    tab.mode = (next) => {
      mode = next;
      for (const b of modes.children) b.setAttribute("aria-pressed", b.value === mode);
      get(".code-box").hidden = !edits();
      viewer.hidden = kind === "text" || mode === "edit";
      if (edits() && !code && library && tab.text !== undefined) {
        code = library.editor(get(".code-box"), { name, text: tab.text, readOnly: tab.readOnly, changed, save: () => tab.save() });
        const kept = localStorage.getItem(draft);
        if (kept) {
          const d = JSON.parse(kept);
          if (d.text !== tab.text) {
            const loaded = { text: tab.text, version };
            code.text = d.text;
            say("With changes that were not saved.", ["Drop them", () => theirs(loaded)]);
            if (d.version !== version) { trouble = ""; conflict(loaded); }
          } else localStorage.removeItem(draft);
        }
      }
      if (isMarkdown && !viewer.hidden && library && tab.text !== undefined) drawMarkdown();
      if (edits() && active() === tab) code?.focus();
      native?.place();
    };
    for (const b of modes.children) b.onclick = () => tab.mode(b.value);
    tab.show = () => { if (edits()) { code?.measure(); code?.focus(); } native?.place(); tab.check(); };
    tab.hide = tab.resize = () => native?.place();
    tab.find = () => { if (code && mode !== "view") code.find(); };
    tab.reload = () => { native?.reload(); tab.check(); };
    tab.end = () => { native?.end(); code?.end(); clearTimeout(waiting); };
    // move follows a file that has another name now.
    tab.move = (to) => {
      const kept = localStorage.getItem(draft);
      localStorage.removeItem(draft);
      path = tab.path = to;
      key = tab.key = `file:${source.key}:${path}`;
      draft = `draft:${key}`;
      name = path.split("/").pop();
      if (kept) try { localStorage.setItem(draft, kept); } catch { /* it is still in the editor */ }
      tab.pick.title = get(".path").textContent = path;
      mark();
      if (!native) return;
      native.end();
      native = nativeView(tab, viewer, source.place, source.address(path), () => !viewer.hidden);
    };
    tab.discard = () => { clearTimeout(waiting); localStorage.removeItem(draft); };
    const timer = setInterval(() => {
      if (!find(key)) clearInterval(timer);
      else if (active() === tab && !document.hidden) tab.check();
    }, 4000);

    select(tab);
    if (kind === "page" || kind === "picture") {
      viewer.classList.add("page");
      native = nativeView(tab, viewer, source.place, source.address(path), () => !viewer.hidden);
    }
    try {
      if (kind === "picture") { tab.mode("view"); return; }
      const [loaded, lib] = await Promise.all([source.load(path), import("./vendor/editor.js")]);
      library = lib;
      settle(loaded);
      if (loaded.readOnly) {
        tab.readOnly = true;
        say("Read only: go-workspace on that computer is older. Update it there to edit.");
      }
      tab.mode(localStorage.getItem(draft) ? (kind === "text" ? "edit" : "both") : mode);
    } catch (error) {
      modes.hidden = true;
      if (kind === "page") { tab.mode("view"); return; } // such as a large one
      viewer.hidden = false;
      viewer.replaceChildren(element("p", "trouble", reason(error)));
    }
  }
  return { open };
}
