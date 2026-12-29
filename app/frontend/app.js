import { Browser, Clipboard, Events, Stream, Window } from "/wails/runtime.js";
import { computers } from "./computers.js";
import { docs, kindOf } from "./docs.js";
import { quickOpen, source, tree } from "./files.js";
import { openMenu } from "./menu.js";
import { projects } from "./projects.js";
import { resources } from "./resources.js";
import { board, browser, call, hostOf, mac, on, project, proxies, remotes, setup } from "./services.js";
import { sheets, tabs as tabbed } from "./sheets.js";
import { init, Terminal, FitAddon } from "./vendor/ghostty-web.js";

// The clipboard of WebKit wants a click just before each copy, which a selection
// or a program in a terminal can't offer. All copies, also those of the terminal
// library, go to that of macOS.
Object.defineProperty(navigator, "clipboard", { value: { writeText: (text) => Clipboard.SetText(text) } });

const $ = (id) => document.getElementById(id);
const reason = (error) => String(error?.message ?? error);
const several = (n, one) => `${n || "No"} ${one}${n === 1 ? "" : "s"}`;
const sentence = (text) => text[0].toUpperCase() + text.slice(1);
const form = $("settings");
const copyText = (text) => navigator.clipboard.writeText(text);
// A page in a tab is a native view, which would cover a menu or a dialog.
const popUp = (items, at) => { active?.hide?.(); openMenu(items, at, { element, icon, closed: () => active?.resize?.() }); active?.hide?.(); };
const covered = () => !$("menu").hidden || Boolean(document.querySelector(".menu, dialog[open]"));
const theme = { background: "#14171c", foreground: "#dfe4ea", cursor: "#58b8a7", selectionBackground: "#39525a" };

const icon = (name) => {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("aria-hidden", "true");
  svg.append(document.createElementNS(svg.namespaceURI, "use"));
  svg.firstChild.setAttribute("href", "#i-" + name);
  return svg;
};

const element = (tag, className, text) => {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
};

const iconButton = (name, label) => {
  const button = element("button", "icon");
  button.type = "button";
  button.title = label;
  button.setAttribute("aria-label", label);
  button.append(icon(name));
  return button;
};

// A button that deletes something asks once more by changing into a question.
function sure(button, question, action) {
  const content = [...button.childNodes];
  button.onclick = () => {
    if (button.classList.contains("sure")) {
      action();
      return;
    }
    button.classList.add("sure");
    button.replaceChildren(question);
    setTimeout(() => { button.classList.remove("sure"); button.replaceChildren(...content); }, 3000);
  };
}

// --- workspaces ---

// Everything the window knows about each workspace. `now` is the selected one:
// all screens show it, and events about the others only change their record.
const workspaces = [];
let now = null;

const record = (info) => ({
  ...info,
  host: hostOf(info.id), // the server that it is on, or empty for this Mac
  status: { state: "stopped" },
  wifi: { state: "off" },
  applied: "", // the settings that it was started with
  networks: [], // the last scan
  scanning: false,
  heard: ["Scan to list the networks around you. It takes about 10 seconds.", false],
  busy: { docker: "", k3s: "", registry: "" }, // what is being done
  failed: { docker: "", k3s: "", registry: "" }, // why the last action failed
  addons: null,
  ports: null, // what can be forwarded from the cluster, and what is
  portNote: "", // why a port could not be forwarded
  versions: null, // the versions of k3s to choose from
  noPorts: "", // why they cannot be listed
  projects: [],
  project: "", // the selected one, or empty for the home folder
  asking: null, // the open form, for a clone or a worktree
  about: "", // the repository that the form is for, empty for a clone
  last: {}, // the last active tab of each project
  autoStart: { docker: false, k3s: false, registry: false, ...info.autoStart },
  access: info.access ?? null, // what may be used; an app from before that choice does not say
  net: { plan: { rest: "", mac: "", wifi: "", phone: "" }, ...info.net, iphone: { on: false, interface: "", ...info.net?.iphone }, policy: { deny: false, ...info.net?.policy, rules: info.net?.policy?.rules ?? [] }, names: info.net?.names ?? [], dns: info.net?.dns ?? [] },
  open: new Set(), // the programs whose hosts are shown
});
// known returns the record of a workspace. A new one may be announced before
// the call that made it returns.
function known(info) {
  let w = workspaces.find((o) => o.id === info.id);
  if (!w) workspaces.push((w = record(info)));
  return w;
}
const running = (w = now) => w.status.state === "running";
const paused = (w = now) => w?.status.state === "paused";
const frozen = () => !onMac && paused(); // what the tabs show stands still

// The servers, as the app lists them: { name, state, computer, address, error }.
let hosts = [];
const macOf = (w = now) => (w.host ? hosts.find((h) => h.name === w.host)?.computer || w.host : "this Mac");
const siblings = (w) => workspaces.filter((o) => o.host === w.host);

// The Macs themselves, by the name of the server, with terminals outside Linux.
// One has tabs like a workspace, but nothing else of one, so it is not in the
// list: `now` stays the selected workspace, and onMac is the Mac that the desk
// shows instead, if any.
const macs = new Map();
function macAt(host) {
  if (!macs.has(host)) macs.set(host, { id: host ? `${host}:@mac` : "@mac", name: "Terminal", host, project: "", last: {}, wifi: { state: "off" } });
  return macs.get(host);
}
let onMac = null;
const spot = () => onMac ?? now; // whose tabs are shown

function selectMac(mac) {
  onMac = mac;
  drawTabs();
  drawWorkspaces();
  drawStatus();
  view("desk");
  openPanel();
  const tab = mac.last[""] ?? tabs.find(here);
  if (tab) select(tab);
  else openShell();
}

// newTerminal opens a shell in the workspace, and newLocalTerminal one of the
// Mac itself, whichever of the two the desk shows.
function newTerminal() {
  if (!now || !running()) return;
  if (onMac) selectWorkspace(now);
  openShell();
}
function newLocalTerminal() {
  const mac = macAt("");
  const first = !tabs.some((t) => t.w === mac); // then selecting it opens one
  selectMac(mac);
  if (!first) openShell();
}

function selectWorkspace(w, name = w.project) {
  const other = now !== w;
  const elsewhere = now?.host !== w.host;
  onMac = null;
  now = w;
  w.project = name;
  if (other) {
    chosen = null;
    fillSettings();
    drawNetworks();
    drawWiFi();
    drawAddons();
    refreshAddons();
    if (!$("wifi").hidden) refreshSaved();
    fillNetwork();
    if (!$("network").hidden) refreshNetwork();
    if (!$("sandbox").hidden) { resourceScreen.workspace(); refreshIdentity(); refreshShares(); }
  }
  if (elsewhere) resourceScreen.measureSnapshots();
  drawTabs();
  drawWorkspaces();
  drawStatus();
  select(w.last[name] ?? tabs.find(here) ?? null);
  openPanel();
}

function drawWorkspaces() {
  // Do not take away a question or a form that somebody is about to answer.
  if (document.querySelector("#workspace-list .sure")) return;
  const focus = document.activeElement?.closest?.(".clone") && document.activeElement;
  const groups = [{ name: "" }, ...hosts];
  $("workspace-list").replaceChildren(...groups.flatMap((h) => [
    groupHead(h),
    ...(!h.name || h.state === "connected" || tabs.some((t) => t.w === macs.get(h.name)) ? [macEntry(macAt(h.name))] : []),
    ...workspaces.filter((w) => w.host === h.name).map(workspaceEntry),
  ]));
  drawPicker();
  focus?.focus();
}

// groupHead names the machine that the workspaces below it are on. This Mac
// looks like all others.
function groupHead(h) {
  const li = element("li", "group");
  const name = element("span", "text", h.name || "This Mac");
  const state = h.name ? h.state : "connected";
  const dot = element("i", `dot ${{ connected: "running", connecting: "starting" }[state] ?? "failed"}`);
  li.append(icon("laptop"), name);
  li.title = [h.computer, h.address, h.error && sentence(h.error)].filter(Boolean).join("\n");
  li.append(dot);
  if (h.computer && h.computer !== h.name) li.append(element("span", "tag", h.computer));
  li.append(element("span", "space"));
  if (state === "connected") {
    const add = iconButton("plus", `New workspace on ${h.name || "this Mac"}`);
    add.onclick = () => openCreate(h.name);
    li.append(add);
  } else if (state === "failed") {
    const again = iconButton("reload", `Connect to ${h.name} again`);
    again.classList.add("always");
    again.onclick = () => remotes("Retry", h.name).catch(() => {});
    li.append(again);
  }
  return li;
}

function macEntry(mac) {
  const li = element("li", "workspace");
  const entry = element("div", "entry");
  entry.classList.toggle("on", onMac === mac);
  const pick = element("button", "pick");
  pick.append(icon("shell"), element("span", "text", mac.name));
  pick.title = mac.host ? `Shells of ${macOf(mac)} itself, outside its sandboxes. It must allow them for your link.`
    : "Shells of this Mac itself, outside the sandbox, in your home folder. They can reach all your files.";
  if (onMac === mac) pick.setAttribute("aria-current", "true");
  pick.onclick = () => selectMac(mac);
  entry.append(pick);
  li.append(entry);
  return li;
}

function workspaceEntry(w) {
  const li = element("li", "workspace");
  const entry = element("div", "entry");
  entry.classList.toggle("on", w === now && !onMac && !running(w)); // else one of its projects is marked
  const pick = element("button", "pick");
  pick.append(element("i", "dot " + w.status.state), element("span", "text", w.name));
  pick.title = `${w.name}: ${w.status.state === "away" ? "not connected" : w.status.state}`;
  pick.setAttribute("aria-expanded", w === now);
  pick.onclick = () => { selectWorkspace(w); view("desk"); };
  entry.append(pick);
  li.append(entry);
  if (w === now && running(w)) {
    const add = iconButton("plus", "Clone a repository");
    add.onclick = () => openForm(w, "");
    entry.append(add);
  }
  if (siblings(w).length > 1 && w.status.state !== "away") {
    const remove = iconButton("trash", `Delete the workspace ${w.name}`);
    sure(remove, "Delete all?", () => { remove.classList.remove("sure"); deleteWorkspace(w); });
    entry.append(remove);
  }
  if (w !== now || !running(w)) return li;
  if (w.asking && !w.about) li.append(w.asking);
  const list = element("ul");
  list.append(projectEntry(w, { name: "" }));
  const isRepo = (p) => !w.projects.some((q) => q.name === p.repo);
  for (const p of w.projects.filter(isRepo)) {
    list.append(projectEntry(w, p));
    if (w.asking && w.about === p.name) list.append(w.asking);
    list.append(...w.projects.filter((q) => q.repo === p.name).map((q) => projectEntry(w, q)));
  }
  li.append(list);
  return li;
}

function projectEntry(w, p) {
  const li = element("li", "entry");
  const on = !onMac && w.project === p.name;
  li.classList.toggle("on", on);
  li.classList.toggle("child", Boolean(p.repo));
  const pick = element("button", "pick");
  const text = element("span", "text");
  text.append(element("span", "", p.repo ? p.branch : p.name || "Home"));
  if (p.branch && !p.repo) text.append(element("small", "", p.branch));
  pick.append(icon(p.repo ? "branch" : p.name ? "folder" : "home"), text);
  pick.title = p.name ? `/projects/${p.name}` : "/root, emptied when the workspace stops";
  if (on) pick.setAttribute("aria-current", "true");
  pick.onclick = () => { selectWorkspace(w, p.name); view("desk"); };
  li.append(pick);
  pick.oncontextmenu = (event) => {
    event.preventDefault();
    popUp([["Copy Path", "copy", () => copyText(p.name ? `/projects/${p.name}` : "/root")]], event);
  };
  if (p.branch && !p.repo) {
    const add = iconButton("branch", `Open another branch of ${p.name} (worktree)`);
    add.onclick = () => openForm(w, p.name);
    li.append(add);
  }
  if (p.name) {
    const remove = iconButton("trash", p.repo ? `Delete the worktree ${p.branch}` : `Delete ${p.name}`);
    sure(remove, "Delete?", async () => {
      remove.classList.remove("sure");
      for (const tab of tabs.filter((t) => t.w === w && t.project === p.name)) closeTab(tab, true);
      try {
        await project("Remove", w.id, p.name);
        if (w.project === p.name && w === now) selectWorkspace(w, p.repo);
      } catch (error) {
        $("trouble").hidden = false;
        $("trouble").textContent = sentence(reason(error));
        setTimeout(() => { $("trouble").hidden = true; }, 8000);
      }
      refreshProjects(w);
    });
    li.append(remove);
  }
  return li;
}

async function refreshProjects(w = now) {
  if (!running(w)) return;
  const before = JSON.stringify(w.projects);
  try {
    w.projects = await project("List", w.id);
  } catch { return; /* stopping, or busy: keep what is shown */ }
  if (w === now && JSON.stringify(w.projects) !== before) drawWorkspaces();
}

// openForm asks for a repository to clone, or for a branch of repo to open in
// a worktree. Asking for the same again closes the form.
function openForm(w, repo) {
  const again = w.asking && w.about === repo;
  w.asking = again ? null : askForm(w, repo);
  w.about = repo;
  drawWorkspaces();
  w.asking?.elements.value.focus();
}

// Whether a workspace may use the SSH keys and git settings of the user.
async function setIdentity(w, on) {
  const all = $("identity").querySelector("input");
  all.disabled = true;
  tellIdentity(on ? "Looking for your keys. 1Password may ask you to unlock it." : "");
  try {
    const got = await call("SetIdentity", w.id, on);
    w.identity = got.on;
    if (w === now) drawIdentity(got);
    return got;
  } catch (error) {
    tellIdentity(sentence(reason(error)), true);
    return { on: w.identity, error: reason(error) };
  } finally {
    all.disabled = false;
    all.checked = Boolean(now.identity);
  }
}

function tellIdentity(text, bad = false) {
  $("identity-note").hidden = !text;
  $("identity-note").textContent = text;
  $("identity-note").classList.toggle("bad", bad);
}

// The whole ~/.ssh/config, with the names and commands in it. It goes with the
// keys, and only the Mac itself can give it away.
async function setSSHConfig(w, on) {
  const box = $("ssh-config").querySelector("input");
  box.disabled = true;
  try {
    const got = await call("SetSSHConfig", w.id, on);
    w.sshConfig = on;
    if (w === now) drawIdentity(got);
  } catch (error) {
    if (w === now) drawSSHConfig({ copyError: reason(error) });
  }
}

function drawSSHConfig({ copied, copyError }) {
  const box = $("ssh-config").querySelector("input");
  $("ssh-config").hidden = Boolean(now.host);
  box.checked = Boolean(now.sshConfig);
  box.disabled = !now.identity;
  const bad = Boolean(copyError) && now.identity;
  $("ssh-config-note").textContent = bad ? `${sentence(copyError)}.`
    : !now.identity ? "Switch on the use of your keys first."
    : copied ? "In use, with the keys from above in place of 1Password's socket. Lines that work only on a Mac are comments. A change on the Mac arrives with the next start."
    : "All of it, also names and commands, at ~/.ssh/config in the workspace. Without it, only its hosts and safe settings are used.";
  $("ssh-config-note").classList.toggle("bad", bad);
}

function drawIdentity({ on, agent, keys, user, error, copied, copyError }) {
  drawSSHConfig({ copied, copyError });
  $("identity").querySelector("input").checked = Boolean(now.identity);
  sheet.sandbox.hint("identity", now.identity ? "In use" : "Off", Boolean(now.identity));
  if (!on || !running()) return tellIdentity(now.identity ? "In use when the workspace runs." : "");
  if (error) return tellIdentity(sentence(error), true);
  const author = user ? ` Commits are by ${user}.` : " Git has no name and email on this Mac.";
  tellIdentity(agent ? `${keys.length === 1 ? "1 key" : `${keys.length} keys`} from ${agent}: ${keys.join(", ")}.${author}` : "");
}

async function refreshIdentity() {
  const w = now;
  try {
    const got = await call("Identity", w.id);
    if (w === now) drawIdentity(got);
  } catch { /* the workspace was deleted */ }
}
$("ssh-config").querySelector("input").onchange = (event) => { event.stopPropagation(); setSSHConfig(now, event.target.checked); };
$("identity").querySelector("input").onchange = (event) => setIdentity(now, event.target.checked);

// The folders of the Mac that a workspace can use.
async function refreshShares() {
  const w = now;
  try {
    const list = await call("Shares", w.id);
    if (w === now) drawShares(w, list);
  } catch { /* the workspace was deleted */ }
}

function drawShares(w, list) {
  sheet.sandbox.hint("shares", several(list.length, "folder"), list.length > 0);
  $("choose-share").hidden = Boolean(w.host); // its folders are chosen on that Mac
  $("shares").querySelector("ul").replaceChildren(...list.map((s) => {
    const lock = element("button", "", s.readOnly ? "Allow changes" : "Make read-only");
    lock.hidden = Boolean(w.host);
    lock.onclick = () => changeShares(w, "Share", s.path, !s.readOnly);
    const end = iconButton("close", `Stop sharing ${s.path}`);
    end.onclick = () => changeShares(w, "Unshare", s.path);
    return item(s.path, s.problem ? sentence(s.problem) : s.readOnly ? "Read only" : "Read and write", s.problem ? "failing" : "", [lock, end]);
  }));
}

async function changeShares(w, method, ...args) {
  const note = $("shares").querySelector("[role=status]");
  note.hidden = true;
  try {
    await call(method, w.id, ...args);
  } catch (error) {
    if (w !== now) return;
    note.textContent = sentence(reason(error));
    note.classList.add("bad");
    note.hidden = false;
  }
  if (w === now) refreshShares();
}
$("choose-share").onclick = () => changeShares(now, "ChooseShare");
Events.On("shares", ({ data }) => { if (data.workspace === now?.id) refreshShares(); });

function askForm(w, repo) {
  const box = $("clone").content.firstElementChild.cloneNode(true);
  const input = box.elements.value;
  const note = box.querySelector(".note");
  const button = box.querySelector("button");
  const withKeys = box.querySelector(".with-keys");
  withKeys.onclick = async () => {
    withKeys.hidden = true;
    button.disabled = true;
    tell("Looking for your keys. 1Password may ask you to unlock it.", false);
    const got = await setIdentity(w, true);
    button.disabled = false;
    if (got.error) return tell(sentence(got.error), true);
    box.requestSubmit();
  };
  const wait = box.querySelector(".progress");
  const tell = (text, bad) => { note.hidden = !text; note.textContent = text; note.classList.toggle("bad", bad); };
  button.textContent = repo ? "Open branch" : "Clone";
  input.placeholder = repo ? "Branch, new or existing" : "owner/name or URL";
  input.setAttribute("aria-label", repo ? `Branch of ${repo}` : "Repository");
  if (repo) {
    tell("Gets a folder and tabs of its own. A new branch starts from the current commit.", false);
    const names = element("datalist");
    names.id = "branches";
    input.setAttribute("list", names.id);
    box.append(names);
    project("Branches", w.id, repo).then((all) => names.replaceChildren(...all.map((b) => new Option("", b)))).catch(() => {});
  }
  const close = () => { if (w.asking === box) w.asking = null; };
  box.onsubmit = async (event) => {
    event.preventDefault();
    button.disabled = true;
    withKeys.hidden = true;
    wait.hidden = false;
    tell(repo ? "Checking out…" : "Cloning…", false);
    try {
      const p = repo ? await project("AddWorktree", w.id, repo, input.value) : await project("Clone", w.id, input.value);
      close();
      await refreshProjects(w);
      if (w === now) selectWorkspace(w, p.name);
    } catch (error) {
      tell(sentence(reason(error)), true);
      withKeys.hidden = Boolean(repo) || Boolean(w.identity) || !reason(error).includes("needs a sign-in");
    }
    button.disabled = false;
    wait.hidden = true;
  };
  box.onkeydown = (event) => { if (event.key === "Escape") { close(); drawWorkspaces(); } };
  return box;
}

function openCreate(host = "") {
  const where = $("create").elements.where;
  const up = hosts.filter((h) => h.state === "connected");
  where.replaceChildren(new Option("This Mac", ""), ...up.map((h) => new Option(h.name, h.name)));
  where.value = host;
  where.closest("label").hidden = !up.length;
  $("create").hidden = false;
  $("new-workspace").setAttribute("aria-expanded", "true");
  $("create").elements.namedItem("name").focus();
}
function closeCreate() {
  $("create").hidden = true;
  $("new-workspace").setAttribute("aria-expanded", "false");
}
$("new-workspace").onclick = () => ($("create").hidden ? openCreate() : closeCreate());
$("create").onsubmit = async (event) => {
  event.preventDefault();
  // A form's own .name wins over the attribute, because a field has that name.
  const field = $("create").elements.namedItem("name");
  const note = $("create").querySelector(".note");
  try {
    // The address of a repository makes a workspace with that project in it.
    const address = field.value.trim();
    const isRepository = /^(https?:\/\/|ssh:\/\/|[\w.-]+@[\w.-]+:)|^[\w-]+\/[\w.-]+$/.test(address);
    const name = isRepository ? address.replace(/\/+$/, "").split(/[/:]/).pop().replace(/\.git$/, "") : address;
    const w = known(await on($("create").elements.where.value, "Create", name));
    field.value = "";
    closeCreate();
    note.classList.remove("bad");
    note.textContent = "A separate sandbox with its own projects, containers and network. The address of a repository also clones it.";
    selectWorkspace(w);
    start(w).then(() => {
      if (!isRepository || !running(w)) return;
      w.about = "";
      w.asking = askForm(w, "");
      w.asking.elements.value.value = address;
      drawWorkspaces();
      w.asking.onsubmit(new Event("submit"));
    });
  } catch (error) {
    note.classList.add("bad");
    note.textContent = sentence(reason(error));
  }
};
async function deleteWorkspace(w) {
  $("delete").querySelector("button").disabled = true;
  try {
    await call("Delete", w.id);
  } catch (error) {
    view("desk");
    $("trouble").hidden = false;
    $("trouble").textContent = sentence(reason(error));
    setTimeout(() => { $("trouble").hidden = true; }, 8000);
    return;
  } finally {
    $("delete").querySelector("button").disabled = false;
  }
  gone(w);
}

// gone removes a workspace that was deleted, here or on the command line.
function gone(w) {
  if (!workspaces.includes(w)) return;
  proxies("SetProxy", w.id, false).catch(() => {});
  for (const tab of tabs.filter((t) => t.w === w)) closeTab(tab, true);
  workspaces.splice(workspaces.indexOf(w), 1);
  if (w === now) {
    const stay = onMac;
    selectWorkspace(siblings(w)[0] ?? workspaces[0]);
    if (stay) selectMac(stay);
    else view("desk");
  } else drawWorkspaces();
}
sure($("delete").querySelector("button"), "Delete everything in it?", () => deleteWorkspace(now));

// --- screens ---

const titles = { projects: "Projects", wifi: "WiFi", network: "Network", addons: "Containers", resources: "Resources", sandbox: "Workspace settings", computers: "Remote servers" };
const scoped = ["wifi", "network", "addons", "sandbox"]; // about the selected workspace
let shown = "desk";

function view(name) {
  shown = name;
  closeMenu();
  $("desk").hidden = name !== "desk";
  $("strip").hidden = $("toggle-side").hidden = name !== "desk";
  for (const n of Object.keys(titles)) $(n).hidden = n !== name;
  $("scoped").hidden = !scoped.includes(name);
  for (const b of document.querySelectorAll("#rail button")) {
    if (b.dataset.view === name) b.setAttribute("aria-current", "page");
    else b.removeAttribute("aria-current");
  }
  drawTitle();
  markMac();
  if (name === "desk") active?.show();
  else active?.hide?.();
  if (name === "addons") refreshAddons();
  if (name === "wifi") refreshSaved();
  if (name === "network") { fillNetwork(); refreshNetwork(); }
  if (name === "projects") projectScreen.show();
  if (name === "resources") resourceScreen.show();
  if (name === "computers") computerScreen.show();
  if (name === "sandbox") { resourceScreen.workspace(); refreshIdentity(); refreshShares(); }
}

// The side panel and the state in the bar below are about the workspace.
const markMac = () => document.body.classList.toggle("on-mac", Boolean(onMac) && shown === "desk");

function drawTitle() {
  $("screen-title").hidden = shown === "desk";
  $("screen-title").textContent = titles[shown] ?? "";
  $("which").hidden = !scoped.includes(shown);
  if (!now) return;
  $("elsewhere").hidden = !now.host;
  $("elsewhere").lastElementChild.textContent = now.status.state === "away" ? `${now.name} is on ${macOf()}, which is not connected.`
    : `${now.name} runs on ${macOf()}. “This Mac” below means that one.`;
}

// The list of workspaces in the title bar, for the screens about one of them.
function drawPicker() {
  const options = (list) => list.map((w) => new Option(w.name, w.id));
  const groups = [["This Mac", workspaces.filter((w) => !w.host)], ...hosts.map((h) => [h.name, workspaces.filter((w) => w.host === h.name)])];
  const key = JSON.stringify(groups.map(([name, list]) => [name, list.map((w) => [w.id, w.name])]));
  if ($("which").dataset.key !== key) {
    $("which").dataset.key = key;
    $("which").replaceChildren(...(hosts.length ? groups.filter(([, list]) => list.length).map(([name, list]) => {
      const group = element("optgroup");
      group.label = name;
      group.append(...options(list));
      return group;
    }) : options(workspaces)));
  }
  if (now) $("which").value = now.id;
}
$("snapshot-state").onclick = () => {
  const w = resourceScreen.holder();
  if (w !== now) selectWorkspace(w);
  view("sandbox");
  sheet.sandbox.show("snapshots");
};
$("which").onchange = () => selectWorkspace(find($("which").value));

for (const b of document.querySelectorAll("[data-view]")) {
  b.onclick = () => view(shown === b.dataset.view ? "desk" : b.dataset.view);
}

// --- settings ---

const read = () => ({
  adapter: form.elements.adapter.checked,
  network: form.elements.network.value,
});

function fillSettings() {
  form.elements.adapter.checked = now.settings.adapter;
  form.elements.network.value = now.settings.network || "open";
  $("delete").hidden = siblings(now).length < 2;
  settingsChanged();
}

function settingsChanged() {
  now.settings = read();
  sheet.network.hint("access", { open: "Everything", local: "Chosen subnets", internet: "Internet only", none: "Nothing" }[now.settings.network]);
  sheet.wifi.hint("adapter", now.settings.adapter ? "Attached" : "Not attached", now.settings.adapter);
  document.querySelector(".apply").hidden = !running() || applying(now) === now.applied;
}

// applying is what only a restart can change. With limited access, that
// includes the list of subnets.
const applying = (w) => JSON.stringify([w.settings, w.settings.network === "local" ? w.net.plan.mac : ""]);

async function start(w = now) {
  w.applied = applying(w);
  let trouble = "";
  try {
    await call("Start", w.id, w.settings);
  } catch (error) {
    trouble = reason(error); // for example, that the adapter is in use
  }
  const status = await call("Status", w.id).catch(() => w.status); // a server can go away
  showStatus(w, trouble && status.state === "stopped" ? { ...status, error: trouble } : status);
}

async function stop(w = now) {
  try {
    await call("Stop", w.id);
    showStatus(w, await call("Status", w.id));
  } catch (error) {
    showStatus(w, { ...w.status, error: reason(error) });
  }
}

// hold pauses the programs of a workspace, or lets them go on.
async function hold(w = now) {
  try {
    await call(paused(w) ? "Resume" : "Pause", w.id);
    showStatus(w, await call("Status", w.id));
  } catch (error) {
    showStatus(w, { ...w.status, error: reason(error) });
  }
}

function showStatus(w, next) {
  const was = w.status.state;
  w.status = next;
  if (running(w)) w.applied ||= applying(w); // something else started it
  if (running(w) && was !== "running") resourceScreen.measureSnapshots(); // the first start after an update takes one
  else if (next.state !== "starting" && !paused(w)) w.applied = "";
  if (!running(w) && !paused(w)) {
    for (const tab of tabs.filter((t) => t.w === w)) closeTab(tab, true);
    w.asking = null;
    w.addons = null;
    w.networks = [];
  }
  if (w === now) {
    drawWorkspaces();
    drawStatus();
    settingsChanged();
    if (was !== w.status.state) { refreshAddons(); drawNetworks(); openPanel(); refreshNetwork(); if (shown === "desk") active?.show(); }
  } else drawWorkspaces();
  if (running(w) && was !== "running") {
    refreshProjects(w);
    if (w === now && !onMac && !tabs.some(here)) openShell();
  }
}

function drawStatus() {
  const { state, error } = now.status;
  const on = running();
  $("state").className = state;
  $("state").textContent = `${now.name}: ${{ running: "running", starting: "starting", paused: "paused", away: "not connected" }[state] ?? "stopped"}`;
  $("power").textContent = on || paused() ? "Stop" : "Start";
  $("pause").hidden = !on && !paused();
  $("pause").textContent = on ? "Pause" : "Resume";
  $("power").disabled = state === "starting" || state === "away";
  $("power-note").textContent = error ? sentence(error) : on ? "Running." : { starting: "Starting…", paused: "Paused. Programs keep their memory and go on when you resume.", away: `Not connected to ${macOf()}.` }[state] ?? "Stopped.";
  $("power-note").classList.toggle("bad", Boolean(error));
  $("add").disabled = $("browse").disabled = !running();
  $("scan").disabled = now.scanning || !on || !now.status.adapter || now.wifi.state !== "off";
  sheet.sandbox.hint("general", { running: "Running", starting: "Starting", paused: "Paused", away: "Not connected" }[state] ?? "Stopped", on);
  $("delete").hidden = siblings(now).length < 2 || state === "away";
  markMac();
  drawNote();
  drawPhoneLink();
  drawTitle();
  notice();
}

function notice() {
  $("notice").hidden = Boolean(active) && !frozen();
  const { state, error } = onMac ? { state: "running" } : now.status;
  const h = hosts.find((o) => o.name === now.host);
  $("message").textContent = { starting: "Starting Linux…", running: "No tab open.", paused: error ? sentence(error) : `${now.name} is paused.`, away: h?.state === "failed" ? h.error || `${now.host} does not answer` : `Connecting to ${now.host}…` }[state]
    ?? (error ? sentence(error) : `${now.name} is stopped.`);
  $("retry").disabled = false;
  $("retry").hidden = state === "starting" || state === "away" && h?.state !== "failed";
  $("retry").textContent = { running: "New Terminal", paused: "Resume", away: "Connect again" }[state] ?? "Start Linux";
  drawNeeds(!onMac && !now.host && state === "stopped");
}

// What Windows still needs to run Linux takes the place of the start button.
let needs = { step: "" };
const stepText = {
  enable: ["Linux runs in the hypervisor of Windows, which is off. Windows will ask for an administrator.", "Switch It On"],
  restart: ["The hypervisor is on after a restart of Windows.", "Restart Windows"],
  none: ["This Windows is a virtual machine and has no hypervisor of its own, so Linux can only run in compatibility mode. It is slower, and Linux programs are not isolated from Windows: use it only for programs that you trust.", "Use Compatibility Mode"],
};
function drawNeeds(stopped) {
  $("compatibility").hidden = !needs.choice || Boolean(now.host);
  $("compatibility").querySelector("input").checked = Boolean(needs.compatible);
  const ask = stopped && !needs.compatible && stepText[needs.step];
  $("compatible").hidden = !ask || needs.step === "none";
  if (!ask) return;
  $("message").textContent = needs.trouble ? sentence(needs.trouble) : ask[0];
  $("retry").textContent = needs.busy ? "Switching on…" : ask[1];
  $("retry").disabled = Boolean(needs.busy);
  if (!$("compatible").classList.contains("sure")) $("compatible").textContent = "Use compatibility mode";
}
async function readNeeds() {
  try { needs = await setup("State"); } catch { /* it needs nothing */ }
  notice();
}
async function setCompatible(on) {
  try {
    await setup("SetCompatible", on);
    await readNeeds();
    if (on && now.status.state === "stopped" && !now.host) start();
  } catch (error) { say(reason(error)); }
}
// meet does the next step, or returns false if there is none.
function meet() {
  if (onMac || now.host || now.status.state !== "stopped" || needs.compatible || !stepText[needs.step]) return false;
  if (needs.step === "none") setCompatible(true);
  else if (needs.step === "restart") setup("Restart").catch((error) => say(reason(error)));
  else {
    needs = { ...needs, busy: true, trouble: "" };
    notice();
    setup("Enable").then(readNeeds, (error) => { needs = { ...needs, busy: false, trouble: reason(error) }; notice(); });
  }
  return true;
}
$("compatible").onclick = () => {
  if ($("compatible").classList.contains("sure")) { $("compatible").classList.remove("sure"); setCompatible(true); return; }
  $("compatible").classList.add("sure");
  $("compatible").textContent = "Slower, and not isolated from Windows. Use it anyway?";
  setTimeout(() => { $("compatible").classList.remove("sure"); notice(); }, 5000);
};
$("compatibility").querySelector("input").onchange = (event) => setCompatible(event.target.checked);

// --- tabs: shells, browsers and files ---

const tabs = [];
let active = null;
const here = (tab) => tab.w === spot() && tab.project === spot().project;
const usable = () => onMac || running(); // whether a shell can start

function addTab(tab, name, symbol) {
  tab.w = spot();
  tab.project = tab.w.project;
  tab.chip = element("div", "tab");
  const pick = element("button", "pick");
  tab.label = element("span", "", name);
  pick.append(icon(symbol), tab.label);
  pick.setAttribute("role", "tab");
  pick.onclick = () => select(tab);
  const close = iconButton("close", `Close ${name}`);
  close.classList.add("close");
  close.onclick = () => closeTab(tab);
  tab.pick = pick;
  tab.chip.append(pick, close);
  $("tabs").append(tab.chip);
  $("terminals").append(tab.box);
  tabs.push(tab);
}

function drawTabs() {
  for (const tab of tabs) tab.chip.hidden = !here(tab);
}

function openShell(command = "") {
  if (!usable()) return;
  view("desk");
  const tab = { box: element("div", "term"), shell: true, panes: [] };
  tab.name = "Shell " + (tabs.filter((t) => t.shell && here(t)).length + 1);
  addTab(tab, tab.name, "shell");
  tab.resize = () => { if (shown === "desk") for (const p of tab.panes) p.fit.fit(); };
  tab.show = () => { tab.resize(); if (!frozen()) tab.pane?.term.focus(); };
  tab.end = () => { for (const p of [...tab.panes]) p.end(); };
  const box = element("div", "pane");
  tab.box.append(box);
  openPane(tab, box, command);
  select(tab);
}

// openPane starts a shell in box. A tab has one or more of them.
function openPane(tab, box, command = "") {
  const pane = { box, id: crypto.randomUUID(), term: new Terminal({ fontFamily: 'Menlo, "Symbols Nerd Font Mono", "FiraCode Nerd Font Mono", "FiraCode Nerd Font", "Cascadia Mono", Consolas, monospace', fontSize: 13, cursorBlink: true, scrollback: 10000, theme }), fit: new FitAddon() };
  const { term } = pane;
  term.loadAddon(pane.fit);
  term.open(box);
  const stream = Stream("terminal");
  const send = (kind, body) => {
    if (stream.readyState !== stream.OPEN) return;
    const frame = new Uint8Array(body.length + 1);
    frame[0] = kind;
    frame.set(body, 1);
    stream.send(frame);
  };
  const resize = () => send(1, [term.cols >> 8, term.cols & 255, term.rows >> 8, term.rows & 255]);
  const encoder = new TextEncoder();
  term.onData((text) => send(0, encoder.encode(text)));
  term.onBinary?.((text) => send(0, Uint8Array.from(text, (c) => c.charCodeAt(0))));
  term.onResize(resize);
  // Edit > Copy. The selection is not one that WebKit knows.
  box.addEventListener("beforecopy", (event) => { if (term.hasSelection()) event.preventDefault(); });
  box.addEventListener("copy", (event) => {
    if (!term.hasSelection()) return;
    event.preventDefault();
    navigator.clipboard.writeText(term.getSelection());
  });
  // OSC 52: tmux, vim and others copy, also over ssh. Only the shell in use may
  // do it, and no program can read the clipboard.
  term.onClipboardWrite((text) => { if (text && active === tab && tab.pane === pane) navigator.clipboard.writeText(text); });
  // OSC 0 and 2: the shell, vim, ssh and others name the tab.
  term.onTitleChange((title) => {
    pane.title = cleanTitle(title);
    if (tab.pane === pane) nameTab(tab);
  });
  stream.onopen = () => { send(2, encoder.encode(`${tab.w.id}/${macs.get(tab.w.host) === tab.w ? pane.id : tab.project}`)); resize(); };
  stream.onmessage = (event) => {
    if (pane.over) return;
    term.write(new Uint8Array(event.data));
    if (command) send(0, encoder.encode(command + "\r")); // the shell is ready
    command = "";
  };
  pane.type = (text) => { send(0, encoder.encode(text)); term.focus(); };
  box.ondragover = (event) => { if (event.dataTransfer.types.includes("text/plain")) event.preventDefault(); };
  box.ondrop = (event) => { event.preventDefault(); focusPane(tab, pane); pane.type(event.dataTransfer.getData("text/plain").replace(/[\p{Cc}]/gu, "") + " "); };
  pane.end = () => {
    if (pane.over) return;
    pane.over = true;
    stream.close();
    term.dispose();
    tab.panes.splice(tab.panes.indexOf(pane), 1);
  };
  stream.onclose = () => { if (!pane.over) closePane(tab, pane); };
  box.addEventListener("focusin", () => focusPane(tab, pane));
  box.addEventListener("pointerdown", () => { focusPane(tab, pane); term.focus(); });
  tab.panes.push(pane);
  focusPane(tab, pane);
  return pane;
}

function focusPane(tab, pane) {
  tab.pane = pane;
  for (const p of tab.panes) p.box.classList.toggle("off", p !== pane);
  nameTab(tab);
  if (onMac && active === tab) followTerminal();
}

// cleanTitle drops characters that are invisible or reverse the text: any
// program, also one on another computer, can send a title.
const cleanTitle = (title) => title.replace(/[\p{Cc}\p{Cf}\s]+/gu, " ").trim().slice(0, 200);

// nameTab shows the title of the shell in use, or the tab's number without one.
function nameTab(tab) {
  const title = tab.pane.title || "";
  tab.label.textContent = title || tab.name;
  tab.pick.title = title ? `${tab.name}: ${title}` : "";
  const close = tab.chip.querySelector(".close");
  close.title = `Close ${title || tab.name}`;
  close.setAttribute("aria-label", close.title);
}

// split puts another shell to the right of the one in use, or below it.
function split(down) {
  const tab = active;
  if (!tab?.shell || !tab.pane || !usable()) return;
  const old = tab.pane;
  const { width, height } = old.box.getBoundingClientRect();
  if (down ? height < 120 : width < 240) return; // no room for two
  const both = element("div", down ? "split down" : "split");
  both.style.flexGrow = old.box.style.flexGrow;
  old.box.style.flexGrow = "";
  old.box.replaceWith(both);
  const box = element("div", "pane");
  both.append(old.box, divider(tab, down), box);
  openPane(tab, box);
  tab.show();
}

function closePane(tab, pane) {
  const both = pane.box.parentElement;
  const at = tab.panes.indexOf(pane);
  pane.end();
  if (!tab.panes.length) return closeTab(tab);
  // What was beside it gets its place.
  const other = [...both.children].find((e) => e !== pane.box && !e.classList.contains("divider"));
  other.style.flexGrow = both.style.flexGrow;
  both.replaceWith(other);
  if (tab.pane === pane) focusPane(tab, tab.panes[Math.max(at - 1, 0)]);
  if (tab === active) tab.show();
}

function divider(tab, down) {
  const line = element("div", "divider");
  line.title = "Drag to resize, double-click for equal sizes";
  const share = (part) => {
    line.previousElementSibling.style.flexGrow = part;
    line.nextElementSibling.style.flexGrow = 1 - part;
    tab.resize();
  };
  line.onpointerdown = (event) => {
    event.preventDefault();
    line.setPointerCapture(event.pointerId);
    const r = line.parentElement.getBoundingClientRect();
    line.onpointermove = (e) => share(Math.min(.9, Math.max(.1, down ? (e.clientY - r.top) / r.height : (e.clientX - r.left) / r.width)));
  };
  line.onpointerup = line.onpointercancel = () => { line.onpointermove = null; tab.pane?.term.focus(); };
  line.ondblclick = () => share(.5);
  return line;
}

// moveFocus goes to the nearest shell in a direction.
function moveFocus(key) {
  const tab = active;
  if (!tab?.shell || !tab.pane) return;
  const middle = (p) => { const r = p.box.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; };
  const [x, y] = middle(tab.pane);
  const across = key === "ArrowLeft" || key === "ArrowRight";
  const sign = key === "ArrowRight" || key === "ArrowDown" ? 1 : -1;
  const [next] = tab.panes.filter((p) => p !== tab.pane).map((p) => {
    const [px, py] = middle(p);
    const ahead = sign * (across ? px - x : py - y);
    return { p, ahead, cost: ahead + 2 * Math.abs(across ? py - y : px - x) };
  }).filter((o) => o.ahead > 1).sort((a, b) => a.cost - b.cost);
  if (next) { focusPane(tab, next.p); next.p.term.focus(); }
}

function select(tab) {
  const before = active;
  active = tab;
  if (tab) tab.w.last[tab.project] = tab;
  if (before !== tab) before?.hide?.();
  for (const t of tabs) {
    t.box.classList.toggle("on", t === tab);
    t.chip.classList.toggle("on", t === tab);
    t.pick.setAttribute("aria-selected", t === tab);
  }
  tab?.chip.scrollIntoView({ block: "nearest", inline: "nearest" });
  if (shown === "desk") tab?.show();
  notice();
}

// closeTab asks once more before it drops changes to a file.
function closeTab(tab, force = false) {
  if (!tabs.includes(tab)) return;
  if (tab.dirty && !force && !tab.warned) {
    select(tab);
    view("desk");
    tab.warned = true;
    const close = tab.chip.querySelector(".close");
    close.classList.add("sure");
    close.replaceChildren("Drop changes?");
    setTimeout(() => { tab.warned = false; close.classList.remove("sure"); close.replaceChildren(icon("close")); }, 3000);
    return;
  }
  if (tab.dirty && !force) tab.discard();
  const row = tabs.filter(here);
  const at = row.indexOf(tab);
  tabs.splice(tabs.indexOf(tab), 1);
  if (tab.w.last[tab.project] === tab) delete tab.w.last[tab.project];
  tab.end?.();
  tab.box.remove();
  tab.chip.remove();
  if (active === tab) select(row[at + 1] ?? row[at - 1] ?? null);
}

new ResizeObserver(() => active?.resize?.()).observe($("terminals"));

// The menu of the + button. A page in a browser tab is a native view, which
// would cover the menu, so it is hidden meanwhile.
function openNew() {
  for (const id of ["split-right", "split-down"]) $(id).hidden = !active?.shell;
  $("browse").hidden = onMac && !onMac.host; // there is a browser for this Mac
  const r = $("new").getBoundingClientRect();
  $("menu").hidden = false;
  $("menu").style.top = `${r.bottom + 4}px`;
  $("menu").style.left = `${Math.min(r.left, innerWidth - 256)}px`;
  $("new").setAttribute("aria-expanded", "true");
  active?.hide?.();
  $("menu").querySelector("button:enabled:not([hidden])").focus();
}

function closeMenu() {
  if ($("menu").hidden) return;
  $("menu").hidden = true;
  $("new").setAttribute("aria-expanded", "false");
  active?.resize?.();
}

$("new").onclick = () => ($("menu").hidden ? openNew() : closeMenu());
$("menu").onkeydown = (event) => {
  if (event.key === "Escape") { closeMenu(); $("new").focus(); }
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    event.preventDefault();
    const all = [...$("menu").querySelectorAll("button:enabled:not([hidden])")];
    const step = event.key === "ArrowDown" ? 1 : -1;
    all[(all.indexOf(document.activeElement) + step + all.length) % all.length].focus();
  }
};
addEventListener("pointerdown", (event) => { if (!event.target.closest("#menu, #new")) closeMenu(); });

// The page of a tab is a native view that the app lays over an element, so it
// has to be told about every move.
let browsers = 0;
let placed = 0;

function nativeView(tab, hole, place, address, visible = () => true, width = () => 0) {
  const id = ++browsers;
  const view = {
    id, page: {}, trouble: "",
    place() {
      const r = hole.getBoundingClientRect();
      const wide = width() ? Math.min(width(), r.width) : r.width;
      const on = active === tab && shown === "desk" && !covered() && !frozen() && !view.trouble && Boolean(view.page.url) && visible();
      return browser("Place", id, ++placed, r.left + (r.width - wide) / 2, innerHeight - r.bottom, wide, r.height, on).catch(() => {});
    },
    async update() {
      try {
        view.page = await browser("State", id);
        view.trouble = view.page.error || "";
      } catch { return; /* closing */ }
      view.draw?.();
      await view.place();
    },
    async run(method, ...args) {
      try {
        await browser(method, ...args);
        await view.update();
      } catch (error) {
        view.trouble = reason(error);
        view.draw?.();
        view.place();
      }
    },
    reload: () => { if (view.page.url) view.run("Do", id, "reload"); },
    end: () => { clearInterval(timer); browser("Close", id).catch(() => {}); },
  };
  const timer = setInterval(() => { if (active === tab) view.update(); }, 500);
  view.opened = view.run("Open", place, id, address).then(() => { if (!tabs.includes(tab)) browser("Close", id).catch(() => {}); }); // closed while it opened
  return view;
}

// The addresses that were opened, for the suggestions.
const addresses = () => { try { return JSON.parse(localStorage.getItem("addresses")) ?? []; } catch { return []; } };
function remember(address) {
  localStorage.setItem("addresses", JSON.stringify([address, ...addresses().filter((a) => a !== address)].slice(0, 30)));
  drawAddresses();
}
const drawAddresses = () => $("addresses").replaceChildren(...addresses().map((a) => new Option("", a)));
drawAddresses();

async function openBrowser(address = "") {
  // Pages go through the network of a workspace, or of the other computer.
  if (onMac ? !onMac.host : !running()) return;
  view("desk");
  const box = $("browser").content.firstElementChild.cloneNode(true);
  const get = (selector) => box.querySelector(selector);
  const bar = get(".bar");
  const finder = get(".finder");
  bar.address.value = address;
  const tab = { box };
  addTab(tab, "Browser", "globe");
  let narrow = false;
  const native = nativeView(tab, get(".page"), tab.w.id, address, undefined, () => (narrow ? 390 : 0));
  const { id, run } = native;
  const draw = native.draw = () => {
    const { page, trouble } = native;
    const wifi = tab.w.wifi ?? {};
    get(".trouble").textContent = trouble || (page.url ? "" : "Enter an address above to open a page.");
    get(".servers").hidden = Boolean(trouble || page.url);
    get(".back").disabled = !page.back;
    get(".forward").disabled = !page.forward;
    get(".reload").disabled = get(".pick-one").disabled = !page.url;
    get(".reload use").setAttribute("href", page.loading ? "#i-close" : "#i-reload");
    get(".reload").title = page.loading ? "Stop" : "Reload";
    get(".reload").setAttribute("aria-label", get(".reload").title);
    get(".via").textContent = page.file ? "File" : wifi.state === "connected" ? `via ${wifi.ssid}` : `via ${macOf(tab.w)}`;
    get(".via").classList.toggle("wifi", !page.file && wifi.state === "connected");
    tab.label.textContent = page.title || page.file?.split("/").pop() || "Browser";
    tab.pick.title = page.title || "";
    if (document.activeElement !== bar.address && page.url && !trouble) bar.address.value = page.file || page.url;
  };
  const go = (to) => { bar.address.blur(); remember(to); run("Load", id, to); };
  bar.onsubmit = (event) => { event.preventDefault(); if (bar.address.value.trim()) go(bar.address.value.trim()); };
  bar.address.onfocus = () => bar.address.select();
  get(".back").onclick = () => run("Do", id, "back");
  get(".forward").onclick = () => run("Do", id, "forward");
  get(".reload").onclick = () => run("Do", id, native.page.loading ? "stop" : "reload");
  // zoom goes one step up or down, or back to the page's own size with 0.
  const sizes = [25, 33, 50, 67, 75, 80, 90, 100, 110, 125, 150, 175, 200, 250, 300, 400, 500];
  let size = 100;
  tab.zoom = (step) => {
    size = step ? sizes[Math.min(Math.max(sizes.indexOf(size) + step, 0), sizes.length - 1)] : 100;
    get(".zoom").textContent = `${size}%`;
    get(".smaller").disabled = size === sizes[0];
    get(".larger").disabled = size === sizes.at(-1);
    run("Zoom", id, size / 100);
  };
  get(".smaller").onclick = () => tab.zoom(-1);
  get(".larger").onclick = () => tab.zoom(1);
  get(".zoom").onclick = () => tab.zoom(0);

  tab.find = () => { finder.hidden = false; native.place(); finder.text.focus(); finder.text.select(); };
  const seek = async (back) => {
    const found = await browser("Find", id, finder.text.value, back).catch(() => false);
    finder.querySelector(".note").textContent = found ? "" : "Not found";
  };
  finder.onsubmit = (event) => { event.preventDefault(); seek(false); };
  finder.querySelector(".previous").onclick = () => seek(true);
  const unfind = finder.querySelector(".done").onclick = () => { finder.hidden = true; native.place(); };
  finder.onkeydown = (event) => { if (event.key === "Escape") unfind(); };

  let telling = 0;
  const tell = (text, lasts = 6000) => {
    get(".told").hidden = !text;
    get(".told").textContent = text;
    native.place();
    clearTimeout(telling);
    if (lasts) telling = setTimeout(() => tell(""), lasts);
  };
  get(".pick-one").onclick = async () => {
    const button = get(".pick-one");
    if (button.getAttribute("aria-pressed") === "true") return run("Do", id, "unpick");
    button.setAttribute("aria-pressed", "true");
    tell("Click a part of the page to copy where it is, its HTML and its look. Escape ends this.", 0);
    try {
      const text = await browser("Pick", id);
      if (text) copyText(text);
      tell(text ? "Copied. Paste it to an agent in a terminal, and say what to change." : "");
    } catch (error) { tell(sentence(reason(error))); }
    button.setAttribute("aria-pressed", "false");
  };
  get(".more").onclick = () => {
    const r = get(".more").getBoundingClientRect();
    const { url, file } = native.page;
    popUp([
      ...(url ? [["Find in Page", "find", tab.find]] : []),
      [narrow ? "Full Width" : "Width of a Phone", "phone", () => { narrow = !narrow; native.place(); }],
      ...(url ? [["Copy Address", "copy", () => copyText(file || url)]] : []),
      ...(url && !file ? [["Open in the Mac's Browser", "globe", () => Browser.OpenURL(url)]] : []),
    ], { x: r.right - 230, y: r.bottom + 4 });
  };
  // What runs in the workspace, while the tab is empty.
  const look = async () => {
    if (!tab.w.settings || native.page.url || native.trouble || active !== tab || document.hidden) return;
    const ports = await project("Servers", tab.w.id).catch(() => []);
    get(".servers").replaceChildren(...ports.map((port) => {
      const li = element("li");
      const button = element("button", "", `localhost:${port}`);
      button.onclick = () => go(`localhost:${port}`);
      li.append(button);
      return li;
    }));
  };
  const looking = setInterval(look, 3000);

  tab.show = () => { draw(); native.place(); look(); if (!native.page.url && !address) bar.address.focus(); };
  tab.hide = tab.resize = native.place;
  tab.end = () => { clearInterval(looking); clearTimeout(telling); native.end(); };
  tab.reload = native.reload;
  tab.address = () => bar.address.focus();
  select(tab);
  await native.opened;
}

// browse opens an address of a terminal or a file: in a tab, over the network of
// its workspace, or for a Mac itself in the user's own browser.
function browse(url) {
  if (!/^https?:\/\//i.test(url)) return;
  if (onMac ? !onMac.host : !running()) Browser.OpenURL(url);
  else openBrowser(url);
}
window.open = (url) => { browse(String(url)); return null; }; // links in terminals

const documents = docs({
  element, addTab, select, nativeView, browse, active: () => active,
  find: (key) => tabs.find((t) => t.key === key),
  reason: (error) => sentence(reason(error)),
});
const openDoc = (from, path, how) => { view("desk"); return documents.open(from, path, how); };

// What changed in a file since the last commit.
async function openDiff(path, status) {
  const key = `diff:${now.id}/${now.project}:${path}`;
  let tab = tabs.find((t) => t.key === key);
  if (!tab) {
    tab = { box: $("diff").content.firstElementChild.cloneNode(true), key, show() {} };
    addTab(tab, path.split("/").pop(), "diff");
    tab.pick.title = path;
    tab.box.querySelector(".path").textContent = `${path}, compared with the last commit`;
    if (status !== "D") {
      const file = element("button", "", "Open file");
      const from = sourceHere();
      file.onclick = () => openDoc(from, path);
      tab.box.querySelector(".bar").append(element("span", "space"), file);
    }
  }
  view("desk");
  select(tab);
  const body = tab.box.querySelector(".body");
  try {
    const text = await project("Diff", tab.w.id, tab.project, path, status);
    if (!text) { body.textContent = "No difference any more."; return; }
    let header = true;
    body.replaceChildren(...text.replace(/\n$/, "").split("\n").map((line) => {
      if (line.startsWith("diff ")) header = true;
      if (line.startsWith("@@")) header = false;
      const kind = header ? "meta" : { "+": "plus", "-": "minus", "@": "place", "\\": "meta" }[line[0]];
      return element("span", kind, line);
    }));
  } catch (error) { body.textContent = sentence(reason(error)); }
}

// --- the side panel: files, traffic, and changes and request of a project ---

const panels = ["traffic", "files", "changes", "review"];
let panelShown = "files"; // for projects
let panelAtHome = "traffic"; // without a project
const offered = () => (onMac ? ["files"] : now.project ? panels : ["traffic", "files"]);
const panelNow = () => (onMac ? "files" : now.project ? panelShown : panelAtHome);
const sourceHere = () => source(onMac ? { mac: true, id: onMac.id, host: onMac.host } : { id: now.id, project: now.project }, { project, mac });
let changes = null; // of the project that the panel is about
let about = ""; // which project that is

function openPanel() {
  const key = onMac ? onMac.id : running() ? `${now.id}/${now.project}` : "";
  $("toggle-side").disabled = !key;
  $("side").hidden = !key || localStorage.getItem("side") === "closed";
  if (key === about) return;
  about = key;
  changes = null;
  followed = "";
  fileTree.show(key ? sourceHere() : null);
  $("folder-name").textContent = "";
  $("review").replaceChildren();
  drawChanges();
  say("");
  drawPanel();
  if (trafficOf !== now) drawTraffic({ programs: [] });
  if (key) { refreshPanel(); if (!onMac) refreshTraffic(); }
}

const say = (text) => { $("side-note").hidden = !text; $("side-note").textContent = text ? sentence(text) : ""; $("side-note").classList.toggle("bad", Boolean(text)); };

function drawPanel() {
  for (const n of panels) {
    const on = n === panelNow();
    $("show-" + n).setAttribute("aria-selected", on);
    $("show-" + n).tabIndex = on ? 0 : -1;
    $("show-" + n).hidden = !offered().includes(n);
    $(n).hidden = !on;
  }
  $("refresh").hidden = panelNow() === "traffic"; // it follows by itself
}

function showPanel(name) {
  if (now.project) panelShown = name;
  else panelAtHome = name;
  drawPanel();
  if (about) { refreshPanel(); refreshTraffic(); }
}

// ask calls the project service, and forgets an answer that comes too late,
// after another project was selected.
async function ask(method, ...args) {
  const key = about;
  const answer = await project(method, now.id, now.project, ...args);
  if (key !== about) throw null;
  return answer;
}

let refreshing = false;
async function refreshPanel() {
  if (refreshing || !about) return;
  refreshing = true;
  const key = about;
  try {
    if (now.project && !onMac) {
      changes = await ask("Changes");
      drawChanges();
      fileTree.git(changes.files);
    }
    if (panelNow() === "files") {
      if (onMac) await followTerminal();
      await fileTree.refresh();
      drawFolder();
    }
    if (panelNow() === "review") await refreshReview();
    say("");
  } catch (error) {
    if (error && key === about) say(reason(error));
  }
  refreshing = false;
  if (key !== about) refreshPanel();
}

const fileTree = tree($("files").querySelector("ul"), {
  element, icon, popUp, copy: copyText, reason, mark: (status) => mark(status),
  say: (text) => say(text), open: (...args) => openDoc(...args),
  gone: (source, path) => { // tabs with changes stay, so that these are not lost
    const key = `file:${source.key}:${path}`;
    for (const tab of tabs.filter((t) => !t.dirty && (t.key === key || t.key?.startsWith(key + "/")))) closeTab(tab);
  },
  renamed: (source, path, to) => { // tabs follow, with their changes
    const key = `file:${source.key}:${path}`;
    for (const tab of tabs.filter((t) => t.key === key || t.key?.startsWith(key + "/"))) {
      const next = to + tab.key.slice(key.length);
      if (tab.dirty || kindOf(tab.path) === kindOf(next)) { tab.move(next); continue; }
      const front = tab === active; // it looks different now, such as Markdown
      closeTab(tab);
      if (front) openDoc(source, next);
    }
  },
  paste: (text) => {
    const tab = [active, ...tabs].find((t) => t?.shell && here(t));
    if (!tab) return;
    select(tab);
    tab.pane.type(text + " ");
  },
});
fileTree.menu($("files").querySelector(".line"), "", "");
$("files").oncontextmenu = (event) => { event.preventDefault(); $("files").querySelector(".line").oncontextmenu(event); };
$("new-file").onclick = () => {
  const r = $("new-file").getBoundingClientRect();
  popUp(fileTree.news(), { x: r.right - 160, y: r.bottom + 4 });
};
$("folder-up").onclick = async () => {
  fileTree.show(sourceHere(), fileTree.root.replace(/\/[^/]*$/, "") || "/");
  refreshPanel();
};
function drawFolder() {
  $("folder-up").hidden = !onMac;
  $("folder-up").disabled = fileTree.root === "/";
  $("folder-name").textContent = onMac ? fileTree.root.split("/").pop() || "/" : now.project || "Home";
  $("folder-name").title = onMac ? fileTree.root : now.project ? `/projects/${now.project}` : "/root, emptied when the workspace stops";
}

// followTerminal shows the folder that the shell in use is in, when that
// changes. So the user can look around in between.
let followed = "";
async function followTerminal() {
  const at = onMac;
  const pane = active?.shell && active.w === at ? active.pane : null;
  if (!pane) return;
  const folder = await mac(at.host, "Where", pane.id).catch(() => "");
  if (!folder || at !== onMac || folder === followed) return;
  followed = folder;
  if (folder === fileTree.root) return;
  fileTree.show(sourceHere(), folder);
  if (!refreshing) refreshPanel();
}

// pathMenu offers the path of a file or folder of the project: the one in the
// workspace, and the one from the top of the project.
function pathMenu(button, path) {
  const full = `/projects/${now.project}/${path}`;
  button.oncontextmenu = (event) => {
    event.preventDefault();
    popUp([
      ["Copy Path", "copy", () => copyText(full)],
      ["Copy Relative Path", "copy", () => copyText(path)],
    ], event);
  };
}

const mark = (status) => {
  const names = { M: "Modified", A: "Added", D: "Deleted", R: "Renamed", U: "Untracked", C: "Conflict" };
  const e = element("span", "mark " + status, status);
  e.title = names[status];
  return e;
};

function drawChanges() {
  const files = changes?.files ?? [];
  $("change-count").hidden = files.length === 0;
  $("change-count").textContent = files.length > 99 ? "99+" : files.length;
  const sync = changes?.ahead || changes?.behind ? ` · ${changes.ahead} to push, ${changes.behind} to pull` : "";
  $("changes").querySelector(".note").textContent = !changes ? "Checking…"
    : !changes.repository ? "This folder is not a git repository."
      : `${changes.branch}${sync} · ${several(files.length, "change")}`;
  $("changes").querySelector("ul").replaceChildren(...files.map((f) => {
    const li = element("li");
    const button = element("button");
    const slash = f.path.lastIndexOf("/") + 1;
    const name = element("span", "name", f.path.slice(slash));
    if (slash) name.append(" ", element("small", "", f.path.slice(0, slash - 1)));
    button.title = f.path;
    pathMenu(button, f.path);
    button.append(name, mark(f.status));
    button.onclick = () => openDiff(f.path, f.status);
    li.append(button);
    return li;
  }));
}

async function refreshReview() {
  const box = $("review");
  if (!box.firstChild) box.append(element("p", "note", "Checking…"));
  const r = await ask("Review").catch((error) => { if (!error) throw error; return { note: sentence(reason(error)) }; });
  if (!r.kind) {
    box.replaceChildren(element("p", "note", r.note));
    return;
  }
  const request = element("div", "request");
  const link = element("button", "", "Open in a browser tab");
  link.onclick = () => openBrowser(r.url);
  request.append(element("span", "pill " + r.state, sentence(r.state)), element("b", "", r.title),
    element("p", "note", `${r.kind} ${r.kind === "PR" ? "#" : "!"}${r.number}${r.review ? ` · ${r.review}` : ""}`), link);
  if (r.checks.length) {
    const list = element("ul", "items");
    list.append(...r.checks.map((c) => item(c.name, sentence(c.state), { passed: "ok", failed: "failing" }[c.state] ?? "")));
    request.append(list);
  }
  box.replaceChildren(request);
}

panels.forEach((name) => {
  $("show-" + name).onclick = () => showPanel(name);
  $("show-" + name).onkeydown = (event) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
    if (!step) return;
    const all = offered();
    const next = all[(all.indexOf(name) + step + all.length) % all.length];
    showPanel(next);
    $("show-" + next).focus();
  };
});
$("refresh").onclick = () => { refreshPanel(); if (!onMac) refreshProjects(); };
$("toggle-side").onclick = () => {
  localStorage.setItem("side", $("side").hidden ? "open" : "closed");
  openPanel();
};
setInterval(() => {
  if (document.hidden || shown !== "desk" || !now) return;
  if (!onMac) refreshProjects();
  if (!$("side").hidden && panelNow() !== "review") refreshPanel();
}, 5000);
setInterval(() => { if (!document.hidden && shown === "desk" && panelNow() === "review" && !$("side").hidden) refreshPanel(); }, 60000);

// --- traffic: which program connects to which host, and rules about it ---

const units = ["bytes", "KB", "MB", "GB", "TB"];
const amount = (n) => {
  let i = 0;
  for (; n >= 1000 && i < units.length - 1; i++) n /= 1000;
  return `${i && n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
};
const usage = (u) => [u.received && `${amount(u.received)} down`, u.sent && `${amount(u.sent)} up`, u.denied && `${u.denied} denied`].filter(Boolean).join(", ");

// The path of a program tells it apart; its name is what people know.
const appName = (app) => (!app ? "Unknown program" : app === "/usr/local/bin/wifi" ? "Browser tabs and WiFi" : app.split(/[/:]/).pop());

// saveNet sends the network settings of w, changed by change, and keeps them
// if they are accepted.
async function saveNet(w, change) {
  const net = structuredClone(w.net);
  change(net);
  await call("SetNet", w.id, net);
  w.net = net;
  if (w === now) { drawRules(); settingsChanged(); }
  refreshTraffic();
}

async function setRule(app, host, allow) {
  const same = (r) => r.app === app && r.host === host;
  try {
    await saveNet(now, (net) => {
      net.policy.rules = net.policy.rules.filter((r) => !same(r));
      if (allow !== null) net.policy.rules.push({ app, host, allow });
    });
    tellRule("");
    return true;
  } catch (error) {
    tellRule(sentence(reason(error)));
    return false;
  }
}

let ruleTold = { until: 0 }; // the list is drawn again and again, which must not wipe a message
function tellRule(text, bad = true) {
  ruleTold = { w: now, until: text ? Date.now() + 8000 : 0 };
  $("rule-note").textContent = text || (now.net.policy.rules.length ? "" : "None yet. The switch of a program or host adds one.");
  $("rule-note").classList.toggle("bad", Boolean(text) && bad);
}

// verdictSwitch has a side for deny and one for allow. The lit side is what
// happens; it has a colour if a rule says so. Pressing that side again removes
// the rule.
function verdictSwitch(app, host) {
  const box = element("span", "verdict");
  const what = [appName(app), host].filter(Boolean).join(" to ");
  box.setAttribute("role", "group");
  box.setAttribute("aria-label", what);
  let state = {};
  const side = (allow) => {
    const b = iconButton(allow ? "check" : "close", "");
    b.className = allow ? "allow" : "deny";
    b.onclick = () => setRule(app, host, state.rule && state.allow === allow ? null : allow);
    return b;
  };
  const sides = [side(false), side(true)];
  box.append(...sides);
  return {
    box,
    update(next) {
      state = next;
      box.classList.toggle("rule", next.rule);
      sides.forEach((b, i) => {
        const on = next.allow === (i === 1);
        const verb = i === 1 ? "Allow" : "Deny";
        b.setAttribute("aria-pressed", on);
        b.disabled = !app && !host;
        b.title = on && next.rule ? `Remove the rule: ${verb.toLowerCase()} ${what}` : `${verb} ${what}${app ? "" : ", for all programs"}`;
        b.setAttribute("aria-label", b.title);
      });
    },
  };
}

// Rows stay the same elements, so that a click is not lost to an update.
let programRows = new Map();

function programRow(w, app) {
  const li = element("li", "program");
  const line = element("div", "line");
  const pick = element("button", "pick");
  const twist = icon("chevron");
  twist.classList.add("twist");
  const text = element("span", "text");
  const details = element("small");
  text.append(element("b", "", appName(app)), details);
  pick.append(twist, text);
  pick.title = app || "It ended before it could be identified, or sends without connecting";
  const control = verdictSwitch(app, "");
  const list = element("ul");
  const hosts = new Map();
  line.append(pick, control.box);
  li.append(line, list);
  pick.onclick = () => { if (!w.open.delete(app)) w.open.add(app); drawTraffic(); };
  return {
    li,
    update(p, find) {
      const named = !find || appName(app).toLowerCase().includes(find) || app.toLowerCase().includes(find);
      const shown = named ? p.hosts : p.hosts.filter((h) => h.host.includes(find) || h.address.includes(find));
      li.hidden = !shown.length;
      const open = w.open.has(app) || Boolean(find) && !named;
      pick.setAttribute("aria-expanded", open);
      details.textContent = [several(p.hosts.length, "host"), usage(p)].filter(Boolean).join(", ");
      li.classList.toggle("busy", Date.now() - Date.parse(p.last) < 2500);
      control.update(p);
      list.hidden = !open;
      if (!open) return;
      sync(list, hosts, shown, (h) => h.host, (h) => hostRow(app, h.host), (row, h) => row.update(h));
    },
  };
}

function hostRow(app, host) {
  const li = element("li", "line");
  const text = element("span", "text");
  const details = element("small");
  text.append(element("span", "", host), details);
  const control = verdictSwitch(app, host);
  li.append(text, control.box);
  return {
    li,
    update(h) {
      details.textContent = [h.ports.slice(0, 3).join(", ") + (h.ports.length > 3 ? " and more" : ""), usage(h)].filter(Boolean).join(", ");
      li.title = `${host}${h.address && h.address !== host ? `, ${h.address}` : ""}\n${several(h.allowed, "connection")}, last ${new Date(h.last).toLocaleTimeString()}`;
      li.classList.toggle("denied", !h.allow);
      li.classList.toggle("busy", Date.now() - Date.parse(h.last) < 2500);
      control.update(h);
    },
  };
}

// sync makes the children of list match items, in their order.
function sync(list, rows, items, key, create, update) {
  const keys = new Set(items.map(key));
  for (const [k, row] of rows) if (!keys.has(k)) { row.li.remove(); rows.delete(k); }
  items.forEach((item, i) => {
    let row = rows.get(key(item));
    if (!row) { row = create(item); rows.set(key(item), row); }
    if (list.children[i] !== row.li) list.insertBefore(row.li, list.children[i] ?? null);
    update(row, item);
  });
}

let traffic = { programs: [] };
let trafficOf = null;

function drawTraffic(next = traffic) {
  traffic = next;
  if (trafficOf !== now) { trafficOf = now; programRows = new Map(); $("programs").replaceChildren(); $("find").value = ""; $("rule").hidden = true; }
  const all = traffic.programs.toSorted((a, b) => appName(a.app).localeCompare(appName(b.app)) || a.app.localeCompare(b.app));
  const find = $("find").value.trim().toLowerCase();
  sync($("programs"), programRows, all, (p) => p.app, (p) => programRow(now, p.app), (row, p) => row.update(p, find));
  const sum = (key) => all.reduce((n, p) => n + p[key], 0);
  $("totals").textContent = all.length ? usage({ sent: sum("sent"), received: sum("received"), denied: sum("denied") }) || "Nothing transferred." : "No connections yet. Programs appear here when they connect.";
  $("clear-traffic").hidden = $("find").hidden = !all.length;
  drawRules();
}

// what the default rules are for
const clusterHosts = { "10.42.0.0/16": "k3s pods", "10.43.0.0/16": "k3s services", "cluster.local": "k3s names" };

function drawRules() {
  const { policy } = now.net;
  for (const b of $("policy").children) b.setAttribute("aria-pressed", policy.deny === (b.value === "deny"));
  if (ruleTold.w !== now || Date.now() > ruleTold.until) tellRule("");
  const rules = policy.rules.toSorted((a, b) => appName(a.app).localeCompare(appName(b.app)) || a.host.localeCompare(b.host));
  $("rules").replaceChildren(...rules.map((r) => {
    const li = element("li");
    const text = element("span", "text");
    text.append(element("span", "", r.host || "Any host"), element("small", "", [r.app ? appName(r.app) : "Any program", clusterHosts[r.host]].filter(Boolean).join(" · ")));
    text.title = [r.app, r.host].filter(Boolean).join(" to ");
    const remove = iconButton("trash", `Remove the rule for ${[r.app && appName(r.app), r.host].filter(Boolean).join(" to ")}`);
    remove.onclick = () => setRule(r.app, r.host, null);
    li.append(text, element("span", r.allow ? "allowed" : "refused", r.allow ? "Allow" : "Deny"), remove);
    return li;
  }));
  $("apps").replaceChildren(...traffic.programs.filter((p) => p.app).map((p) => new Option(appName(p.app), p.app)));
}

async function refreshTraffic() {
  if (document.hidden || shown !== "desk" || !about || $("side").hidden || panelNow() !== "traffic") return;
  const w = now;
  try {
    const next = await call("Traffic", w.id);
    if (w === now) drawTraffic(next);
  } catch { /* the workspace is gone */ }
}

for (const b of $("policy").children) {
  b.onclick = () => saveNet(now, (net) => { net.policy.deny = b.value === "deny"; }).catch((error) => tellRule(sentence(reason(error))));
}
// The file is saved on this Mac, also for a workspace of another one.
async function exportRules() {
  const w = now;
  try {
    const path = await on("", "ExportRules", w.name, w.net.policy);
    if (path && w === now) tellRule(`Saved as ${path}`, false);
  } catch (error) {
    if (w === now) tellRule(sentence(reason(error)));
  }
}
for (const id of ["rules-head", "rules", "rule-note"]) {
  $(id).oncontextmenu = (event) => {
    event.preventDefault();
    popUp([["Export Rules…", "export", exportRules]], event);
  };
}
$("find").oninput = () => drawTraffic();
$("clear-traffic").onclick = async () => { await call("ClearTraffic", now.id); refreshTraffic(); };
$("new-rule").onclick = () => {
  $("rule").hidden = !$("rule").hidden;
  $("new-rule").setAttribute("aria-expanded", !$("rule").hidden);
  if (!$("rule").hidden) $("rule").elements.app.focus();
};
$("rule").onsubmit = async (event) => {
  event.preventDefault();
  const { app, host } = $("rule").elements;
  if (!await setRule(app.value.trim(), host.value.trim().toLowerCase(), event.submitter?.value !== "deny")) return;
  // The rule is now in the form that the app keeps it in.
  const w = now;
  const saved = (await on(w.host, "List")).find((x) => x.id === w.id.slice(w.host ? w.host.length + 1 : 0));
  w.net.policy.rules = saved.net.policy.rules ?? [];
  app.value = host.value = "";
  $("new-rule").click();
  drawRules();
};
setInterval(refreshTraffic, 5000); // also lets the marks of activity fade
Events.On("traffic", ({ data }) => { if (data.workspace === now?.id) refreshTraffic(); });

// --- network: interfaces, names, routes ---

const pathsForm = $("paths");
const count = (text) => {
  const words = text.replace(/#.*$/gm, "").replace(/\s(-l|-r|-e|--listen|--remote|--ssh-cmd|--method)\s+\S+/g, " ");
  const all = words.match(/(-x\s*)?\b\d+\.\d+\.\d+\.\d+(\/\d+)?/g) ?? [];
  const out = all.filter((a) => a.startsWith("-x")).length;
  return [all.length - out && `${all.length - out} listed`, out && `${out} left out`].filter(Boolean).join(", ");
};

function fillNetwork() {
  const { plan, dns } = now.net;
  pathsForm.elements.rest.value = plan.rest || "wifi";
  pathsForm.elements.mac.value = plan.mac;
  pathsForm.elements.wifi.value = plan.wifi;
  pathsForm.elements.phone.value = plan.phone ?? "";
  pathsForm.elements["phone-on"].checked = now.net.iphone.on;
  pathsForm.elements.interface.replaceChildren(); // drawPhone fills it
  $("servers").elements.dns.value = dns.join(", ");
  for (const f of [pathsForm, $("servers")]) told(f, "");
  $("answers").replaceChildren();
  drawPhone();
  editedNetwork();
  drawPinned();
  drawLinks({ links: [], routes: [], dns: [] });
}

function told(f, text, bad = false) {
  const note = f.querySelector(".told");
  note.textContent = text;
  note.classList.toggle("bad", bad);
}

const readPlan = () => ({ rest: pathsForm.elements.rest.value, mac: pathsForm.elements.mac.value, wifi: pathsForm.elements.wifi.value, phone: pathsForm.elements.phone.value });
const readPhone = () => ({ on: pathsForm.elements["phone-on"].checked, interface: pathsForm.elements.interface.value });
const readServers = () => $("servers").elements.dns.value.split(/[\s,;]+/).filter(Boolean);

function editedNetwork() {
  sheet.network.hint("interfaces", { mac: sentence(macOf()), wifi: "WiFi first", phone: "iPhone first" }[now.net.plan.rest || "wifi"]);
  sheet.network.hint("names", now.net.names.length ? `${now.net.names.length} pinned` : now.net.dns.length ? "Own servers" : "Automatic");
  const { plan, dns, iphone } = now.net;
  for (const way of ["mac", "wifi", "phone"]) {
    const field = pathsForm.elements[way];
    field.closest("label").querySelector(".found").textContent = count(field.value);
    field.rows = Math.min(Math.max(field.value.split("\n").length, 3), 10);
  }
  for (const name of ["phone", "interface"]) pathsForm.elements[name].disabled = !pathsForm.elements["phone-on"].checked;
  pathsForm.elements.rest[2].disabled = !pathsForm.elements["phone-on"].checked;
  pathsForm.querySelector(".save button").disabled = JSON.stringify([readPlan(), readPhone()]) === JSON.stringify([{ rest: plan.rest || "wifi", mac: plan.mac, wifi: plan.wifi, phone: plan.phone ?? "" }, iphone]);
  $("servers").querySelector(".save button").disabled = readServers().join() === dns.join();
}
pathsForm.oninput = $("servers").oninput = editedNetwork;

async function submitNet(f, change) {
  const w = now;
  try {
    await saveNet(w, change);
    if (w !== now) return false;
    editedNetwork();
    told(f, running() ? "Saved and in use." : "Saved.");
    refreshNetwork();
    return true;
  } catch (error) {
    told(f, sentence(reason(error)), true);
    return false;
  }
}
pathsForm.onsubmit = (event) => { event.preventDefault(); submitNet(pathsForm, (net) => { net.plan = readPlan(); net.iphone = readPhone(); }).then(refreshPhone); };
$("servers").onsubmit = (event) => { event.preventDefault(); submitNet($("servers"), (net) => { net.dns = readServers(); }); };
$("names").onsubmit = async (event) => {
  event.preventDefault();
  const { host, address } = $("names").elements;
  if (await pin(host.value, address.value)) { host.value = address.value = ""; $("answers").replaceChildren(); }
};

async function pin(name, address) {
  const clean = name.trim().toLowerCase().replace(/\.$/, "");
  const ok = await submitNet($("names"), (net) => {
    net.names = [...net.names.filter((n) => n.name !== clean), { name: clean, address: address.trim() }];
  });
  if (ok) drawPinned();
  return ok;
}

function drawPinned() {
  $("pinned").replaceChildren(...now.net.names.map((n) => {
    const li = element("li");
    const text = element("span", "text");
    text.append(element("span", "", n.name), element("small", "", n.address));
    const remove = iconButton("trash", `Remove ${n.name}`);
    remove.onclick = async () => {
      if (await submitNet($("names"), (net) => { net.names = net.names.filter((o) => o.name !== n.name || o.address !== n.address); })) drawPinned();
    };
    li.append(text, remove);
    return li;
  }));
}

$("resolve").onclick = async () => {
  const w = now;
  const { host, address } = $("names").elements;
  $("resolve").disabled = true;
  told($("names"), "Looking up…");
  try {
    const found = await call("Resolve", w.id, host.value);
    if (w === now) {
      told($("names"), `${found.length === 1 ? "One address" : `${found.length} addresses`} for ${host.value.trim()}.`);
      $("answers").replaceChildren(...found.map((a) => {
        const li = element("li");
        const use = element("button", "", "Use");
        use.type = "button";
        use.setAttribute("aria-label", `Use ${a.address}`);
        use.onclick = () => { address.value = a.address; address.focus(); };
        const text = element("span", "text");
        text.append(element("span", "", a.address), element("small", "", a.interface ? `through ${linkName(a.interface)}` : "no route"));
        li.append(text, use);
        return li;
      }));
    }
  } catch (error) {
    if (w === now) { told($("names"), sentence(reason(error)), true); $("answers").replaceChildren(); }
  }
  $("resolve").disabled = !running();
};

const linkName = (dev) => ({ eth0: macOf(), phone0: "the iPhone", wlan0: now.wifi.ssid ? `WiFi (${now.wifi.ssid})` : "WiFi", docker0: "Docker", cni0: "k3s", lo: "Linux itself" }[dev] ?? dev);

const facts = (link) => {
  const of = (family) => link.addr_info.filter((a) => a.family === family).map((a) => `${a.local}/${a.prefixlen}`).join(", ");
  const { rx, tx } = link.stats64 ?? {};
  return [
    ["Interface", link.ifname],
    ["Address", [of("inet"), of("inet6")].filter(Boolean).join(", ") || "none"],
    link.link_type === "ether" && ["Hardware", link.address],
    ["MTU", String(link.mtu)],
    rx?.bytes + tx?.bytes > 0 && ["Traffic", `${amount(rx.bytes)} down, ${amount(tx.bytes)} up`],
  ].filter(Boolean);
};

function drawLinks({ links, routes, dns }) {
  const known = [];
  for (const box of document.querySelectorAll(".way")) {
    const link = links.find((l) => l.ifname === box.dataset.link);
    known.push(box.dataset.link);
    const via = routes.find((r) => r.dev === box.dataset.link && r.gateway)?.gateway;
    const list = link ? [...facts(link), via && ["Gateway", via]].filter(Boolean)
      : [["Status", !running() ? "The workspace is stopped" : box.dataset.way === "wifi" ? "Not connected" : box.dataset.way === "phone" ? "Switched off" : "Switched off under Access"]];
    if (link && box.dataset.way === "wifi" && now.wifi.ssid) list.unshift(["Network", now.wifi.ssid]);
    box.querySelector("dl").replaceChildren(...list.flatMap(([k, v]) => [element("dt", "", k), element("dd", "", v)]));
  }
  $("other-links").replaceChildren(...links.filter((l) => !known.includes(l.ifname) && !l.ifname.startsWith("veth")).map((l) => {
    const li = element("li");
    const text = element("span", "text");
    text.append(element("span", "", sentence(linkName(l.ifname))), element("small", "", facts(l).map(([k, v]) => (k === "MTU" ? `MTU ${v}` : v)).join(", ")));
    li.append(text);
    return li;
  }));
  $("servers-now").textContent = now.net.dns.length ? "" : dns.length ? `In use: ${dns.map((d) => (d === "10.0.2.3" ? "those of this Mac" : d)).join(", ")}` : "";
  $("routes").parentElement.hidden = $("routes").hidden = !routes.length;
  $("routes-note").hidden = Boolean(routes.length);
  $("routes-note").textContent = running() ? "No routes." : "Start the workspace to see its routes.";
  $("routes").tBodies[0].replaceChildren(...routes.map((r) => {
    const tr = element("tr");
    tr.append(element("td", "", r.dst === "default" ? "Everything else" : r.dst), element("td", "", r.dev ?? ""), element("td", "", r.gateway ?? "direct"));
    return tr;
  }));
}

// What the Mac has that phone0 could leave through, and whether it does.
const macLabel = (i) => [i.name, i.label, i.address].filter(Boolean).join(", ");

function drawPhone() {
  const form = pathsForm.elements;
  const { macs = [], state = null } = now.phone ?? {};
  const keep = form.interface.options.length ? form.interface.value : now.net.iphone.interface;
  const options = [new Option("The iPhone, found by its name", "")];
  for (const i of macs) if (!i.phone) options.push(new Option(macLabel(i), i.name));
  if (keep && !macs.some((i) => i.name === keep)) options.push(new Option(`${keep} (not connected)`, keep));
  form.interface.replaceChildren(...options);
  form.interface.value = keep;
  $("mac-links").replaceChildren(...macs.map((i) => {
    const li = element("li");
    const text = element("span", "text");
    text.append(element("span", "", i.phone ? `${i.label || i.name} (the iPhone)` : i.label || i.name), element("small", "", [i.name, i.address].filter(Boolean).join(", ")));
    li.append(text);
    li.classList.toggle("ok", Boolean(i.phone));
    return li;
  }));
  const on = now.net.iphone.on;
  const note = $("phone-state");
  note.classList.toggle("bad", Boolean(on && state && !state.found));
  const there = macs.find((i) => (form.interface.value ? i.name === form.interface.value : i.phone));
  note.textContent = !state ? "" : !on ? (there ? `${there.phone ? "The iPhone" : there.label || there.name} is connected, with ${there.address}. It is not used.` : "The iPhone is not connected.")
    : state.found ? `Connected through ${state.interface}, with ${state.address}.${state.problem ? ` ${sentence(state.problem)}` : ""}`
    : `Not connected. ${sentence(state.reason || "Nothing goes through the iPhone until it is.")}`;
}

async function refreshPhone() {
  const w = now;
  if (w.status.state === "away") return;
  try {
    const [macs, state] = await Promise.all([on(w.host, "MacInterfaces"), call("PhoneState", w.id)]);
    w.phone = { macs, state };
  } catch (error) {
    w.phone = { macs: [], state: null };
  }
  if (w !== now) return;
  drawPhoneLink();
  if (!$("network").hidden) { drawPhone(); editedNetwork(); }
}

// The iPhone has an icon of its own in the status bar while it is attached, or
// while the workspace waits for it.
function drawPhoneLink() {
  const { macs = [], state = null } = now.phone ?? {};
  const there = macs.find((i) => i.phone);
  const on = now.net.iphone.on && (!now.net.iphone.interface || now.net.iphone.interface === there?.name);
  const used = on && running() && Boolean(state?.found);
  const button = $("phone-link");
  button.hidden = !there && !on;
  button.classList.toggle("on", used);
  button.lastElementChild.textContent = used ? "iPhone in use" : there ? "iPhone" : "iPhone not attached";
  button.title = used ? `${now.name} can use the mobile data of the iPhone (${there?.name ?? state.interface}, ${state.address})`
    : there ? `An iPhone shares its connection over USB (${there.name}, ${there.address}). ${now.name} does not use it. Click to change that.`
    : `${now.name} is set to use an iPhone, but none shares its connection over USB.`;
}
$("phone-link").onclick = () => {
  view("network");
  sheet.network.show("interfaces");
  ways.show("phone");
  document.querySelector('.way[data-way="phone"] input').focus();
};
setInterval(() => { if (!document.hidden) refreshPhone(); }, 3000);

// The proxy that programs on this Mac may use.
async function refreshProxy(change) {
  const w = now;
  const box = $("proxy");
  const note = box.querySelector(".note");
  $("proxy-ssh").textContent = `ssh -o ProxyCommand='go-workspace proxy ${w.id} %h %p' user@host`;
  let state = { on: false };
  let trouble = "";
  try {
    if (change !== undefined) await proxies("SetProxy", w.id, change);
  } catch (error) { trouble = reason(error); }
  try { state = await proxies("Proxy", w.id); } catch (error) { trouble ||= reason(error); }
  if (w !== now) return;
  trouble ||= state.error ?? "";
  box.querySelector("input").checked = state.on;
  box.querySelector(".given").hidden = !state.on || Boolean(state.error);
  box.querySelector("code").textContent = `export http_proxy=http://${state.address} https_proxy=http://${state.address} all_proxy=socks5h://${state.address}`;
  note.hidden = !trouble;
  note.textContent = trouble && sentence(trouble);
  note.classList.toggle("bad", Boolean(trouble));
  sheet.network.hint("proxy", state.on ? "On" : "", state.on);
}
$("proxy").querySelector("input").onchange = (event) => refreshProxy(event.target.checked);
for (const code of [$("proxy-ssh"), $("proxy").querySelector("code")]) code.nextElementSibling.onclick = () => copyText(code.textContent);

async function refreshNetwork() {
  refreshProxy();
  refreshPhone();
  $("resolve").disabled = !running();
  $("network-note").textContent = now.wifi.problem ? sentence(now.wifi.problem) : "";
  $("network-note").classList.add("bad");
  if ($("network").hidden) return;
  if (!running()) { drawLinks({ links: [], routes: [], dns: [] }); return; }
  const w = now;
  try {
    const next = await call("Interfaces", w.id);
    if (w === now) drawLinks(next);
  } catch (error) {
    if (w === now) $("network-note").textContent = sentence(reason(error));
  }
}
$("refresh-network").onclick = refreshNetwork;

// --- WiFi ---

let chosen = null; // the BSSID whose connect form is open
let saved = new Set(); // names with a password in the keychain

function note(w, text, bad = false) {
  w.heard = [text, bad];
  if (w === now) drawNote();
}

function drawNote() {
  const missing = now.status.missing;
  $("scan-note").textContent = missing
    ? "The USB WiFi adapter is not plugged in. Everything but WiFi works without it. To use it, plug it in, then stop and start this workspace."
    : now.heard[0];
  $("scan-note").classList.toggle("bad", !missing && now.heard[1]);
  $("progress").hidden = !now.scanning;
}

async function scan() {
  const w = now;
  w.scanning = true;
  $("progress").className = "progress timed";
  note(w, "Listening on every channel…");
  drawStatus();
  try {
    w.networks = (await call("Scan", w.id)) ?? [];
    note(w, w.networks.length === 0 ? "No networks heard. Move the adapter and scan again."
      : `${w.networks.length} heard at ${new Date().toLocaleTimeString()}. Select one to connect.`);
  } catch (error) {
    note(w, sentence(reason(error)), true);
  }
  w.scanning = false;
  drawNote();
  drawStatus();
  await refreshSaved();
}

async function refreshSaved() {
  try {
    saved = new Set(await on(now.host, "SavedNetworks"));
  } catch { /* without the keychain, ask for passwords */ }
  $("known").querySelector(".note").textContent = saved.size ? `Kept in the Keychain of ${macOf()}, for all workspaces.` : "No passwords saved.";
  sheet.wifi.hint("passwords", saved.size ? `${saved.size} saved` : "None");
  $("known").querySelector("ul").replaceChildren(...[...saved].sort().map((name) => {
    const li = element("li");
    const forget = element("button", "", "Forget");
    forget.setAttribute("aria-label", `Forget the password of ${name}`);
    forget.onclick = () => forgetNetwork(name);
    li.append(element("span", "text", name), forget);
    return li;
  }));
  drawNetworks();
}

async function forgetNetwork(name) {
  await on(now.host, "Forget", name).catch((error) => note(now, reason(error), true));
  refreshSaved();
}

function drawNetworks() {
  // Keep a form that somebody is typing a password in.
  if (document.activeElement?.closest?.(".join") && now.networks.some((n) => n.bssid === chosen)) return;
  $("networks").replaceChildren(...now.networks.flatMap((n) => (n.bssid === chosen ? [row(n), joinRow(n)] : [row(n)])));
  drawNote();
}

// Names come from strangers' access points: only ever set them as text.
function row(network) {
  const { wifi } = now;
  const li = element("li", "network");
  li.classList.toggle("open", network.bssid === chosen);
  li.classList.toggle("on", network.bssid === wifi.bssid);
  const button = element("button");
  button.setAttribute("aria-expanded", network.bssid === chosen);
  button.title = `${network.bssid}, 802.11${network.standard}, ${network.width_mhz} MHz`;
  const secured = network.security !== "open";
  const text = element("span", "text");
  text.append(
    element("b", network.ssid ? "" : "unnamed", network.ssid || "Hidden network"),
    element("small", "", `${secured ? network.security : "Open"} · channel ${network.channel} · ${network.signal_dbm} dBm`),
  );
  button.append(signal(network.signal_dbm), text);
  if (network.bssid === wifi.bssid) button.append(icon("check"));
  else if (secured) button.append(icon("lock"));
  button.onclick = () => {
    chosen = chosen === network.bssid ? null : network.bssid;
    drawNetworks();
    const open = document.querySelector(".join");
    open?.scrollIntoView({ block: "nearest" });
    (open?.querySelector("input[type=password]:not([hidden] *)") ?? document.querySelector(".network.open button"))?.focus();
  };
  li.append(button);
  return li;
}

// Four bars, as on a phone. The exact figure is in the text.
function signal(dbm) {
  const svg = icon("");
  svg.replaceChildren();
  svg.setAttribute("viewBox", "0 0 20 20");
  svg.classList.add("signal");
  [-85, -75, -67, -55].forEach((least, i) => {
    const bar = document.createElementNS(svg.namespaceURI, "rect");
    const height = 4 + i * 4;
    for (const [k, v] of Object.entries({ x: 1.5 + i * 4.5, y: 18 - height, width: 3, height, rx: 1 })) bar.setAttribute(k, v);
    bar.classList.toggle("lit", dbm >= least);
    svg.append(bar);
  });
  return svg;
}

function joinRow(network) {
  const w = now;
  const li = $("join").content.firstElementChild.cloneNode(true);
  const get = (selector) => li.querySelector(selector);
  const problem = network.ssid ? network.problem : "Hidden networks are not supported.";
  const secured = network.security !== "open";
  const known = saved.has(network.ssid);
  get(".problem").hidden = !problem;
  get(".problem").textContent = problem ? sentence(problem) : "";
  get(".password").hidden = get(".remember").hidden = Boolean(problem) || !secured || known;
  get(".saved").hidden = Boolean(problem) || !secured || !known;
  get(".open").hidden = Boolean(problem) || secured;
  get(".connect").hidden = Boolean(problem);
  get(".link").onclick = (event) => { event.currentTarget.blur(); forgetNetwork(network.ssid); };
  const fields = get("form");
  fields.onsubmit = async (event) => {
    event.preventDefault();
    const password = fields.password.value;
    if (secured && !known && password.length < 8) {
      get(".problem").hidden = false;
      get(".problem").classList.add("bad");
      get(".problem").textContent = "A WiFi password has at least 8 characters.";
      fields.password.focus();
      return;
    }
    document.activeElement?.blur();
    try {
      await call("Connect", w.id, {
        ssid: network.ssid, bssid: network.bssid, channel: network.channel,
        secured, password, remember: fields.remember.checked,
      });
    } catch (error) {
      note(w, sentence(reason(error)), true);
    }
  };
  return li;
}

function showWiFi(w, next) {
  const was = w.wifi;
  w.wifi = next;
  const on = next.state !== "off";
  const settled = was.state !== next.state && (!on || next.state === "connected");
  if (!on && was.state !== "off") note(w, next.error ? sentence(next.error) : "Disconnected.", Boolean(next.error));
  if (w !== now) return;
  if (next.state === "connected" && was.state !== "connected") chosen = null;
  drawWiFi();
  drawStatus();
  if (settled) refreshSaved();
  if (next.internet === "login" && was.internet !== "login") openBrowser(next.login);
}

function drawWiFi() {
  const { wifi } = now;
  const on = wifi.state !== "off";
  $("link").hidden = !on;
  $("link-name").textContent = wifi.ssid ?? "";
  const internet = { yes: "Internet works", no: "No internet access", login: "Waiting for you to log in" }[wifi.internet];
  $("link-state").classList.toggle("bad", Boolean(wifi.error));
  $("link-state").textContent = {
    searching: "Looking for the network…",
    joining: "Joining…",
    addressing: "Joined, getting an address…",
    connected: wifi.error || `${internet ?? "Connected"} · address ${wifi.address?.split("/")[0]}${wifi.link ? ` · ${wifi.link}` : ""} · channel ${wifi.channel} · access point ${wifi.bssid}`,
  }[wifi.state] ?? "";
  $("disconnect").textContent = wifi.state === "connected" ? "Disconnect" : "Cancel";
  $("login").hidden = wifi.internet !== "login";
  sheet.wifi.hint("networks", wifi.state === "connected" ? wifi.ssid : on ? "Connecting" : "Not connected", wifi.state === "connected");
  $("wifi-state").classList.toggle("on", wifi.state === "connected");
  $("wifi-state").lastElementChild.textContent = wifi.state === "connected" ? wifi.ssid : on ? "Connecting…" : "Not connected";
}

// --- Docker and k3s ---

const addonTexts = {
  docker: { title: "Docker", icon: "box", list: "Containers", none: "No containers yet.", absent: "Run containers in the workspace. Installing downloads about 100 MB." },
  k3s: { title: "Kubernetes", icon: "cluster", list: "Pods", none: "No pods yet.", absent: "Run a one-node cluster in the workspace. Installing downloads about 100 MB, then its images." },
  registry: { title: "Image registry", icon: "files", list: "Images", none: "No images yet.", absent: "Keep images at localhost:5000 in the workspace, for tools that push and pull, and for pods with imagePullPolicy: Always. Docker and k3s do not need it: they share the images that you build." },
};
const addonTabs = {};

// accessSwitch decides about docker, k3s or tailscale. It works at once.
const accessTrouble = {};
function accessSwitch(option, service) {
  const box = option.querySelector("input");
  box.onchange = async () => {
    const w = now;
    box.disabled = true;
    accessTrouble[service] = "";
    try {
      await call("SetAccess", w.id, service, box.checked);
      w.access = { ...w.access, [service]: box.checked };
    } catch (error) {
      accessTrouble[service] = sentence(reason(error));
    }
    box.disabled = false;
    if (w === now) drawAddons();
    await refreshAddons(w);
  };
}
function drawAccess(option, service, note) {
  const box = option.querySelector("input");
  option.hidden = !now.access;
  if (!box.disabled) box.checked = Boolean(now.access?.[service]);
  const small = option.querySelector("small");
  small.textContent = accessTrouble[service] || note;
  small.classList.toggle("bad", Boolean(accessTrouble[service]));
}

const tailscaleBox = $("tailscale").querySelector(".box");
accessSwitch(tailscaleBox.querySelector(".option"), "tailscale");
tailscaleBox.querySelector(".copy").onclick = () => copyText("tailscale up");
function drawTailscale() {
  sheet.addons.offer("tailscale", Boolean(now.access));
  if (!now.access) return;
  const on = now.access.tailscale;
  const t = running() ? now.addons?.tailscale : null;
  const joined = on && t?.state === "running";
  drawAccess(tailscaleBox.querySelector(".option"), "tailscale", !on ? "It does not run. A login is kept."
    : !running() ? "It starts with the workspace once you have logged in."
    : joined ? [t.name, ...(t.addresses ?? [])].filter(Boolean).join(" · ")
    : t?.state === "starting" ? "Starting…"
    : "Not logged in. Run this in a terminal of the workspace:");
  tailscaleBox.querySelector(".code").hidden = !on || !t || joined || t.state === "starting";
  sheet.addons.hint("tailscale", !on ? "Off" : joined ? "Connected" : "Allowed", joined);
}
for (const [name, { title, icon: symbol, list }] of Object.entries(addonTexts)) {
  const box = $("addon").content.firstElementChild.cloneNode(true);
  Object.assign(box.dataset, { name, sheet: name, title, icon: symbol });
  box.querySelector("[data-tab=list]").dataset.title = list;
  box.querySelector("h2").textContent = title;
  const remove = box.querySelector(".remove");
  remove.title = `Remove ${title} and all its data`;
  remove.setAttribute("aria-label", remove.title);
  sure(remove, "Delete all data?", () => addon(name, "remove"));
  box.querySelector(".toggle").onclick = () =>
    addon(name, ["running", "starting"].includes(now.addons?.[name]?.state) ? "stop" : "start");
  const mac = box.querySelector(".mac");
  if (name === "registry") { // three lines, each to copy
    mac.querySelector(".note").textContent = "Push an image with docker, then use it in a pod:";
    for (const line of ["docker push localhost:5000/app", "image: localhost:5000/app"]) {
      const code = mac.querySelector(".code").cloneNode(true);
      code.querySelector("code").textContent = line;
      mac.append(code);
    }
    mac.querySelector("code").textContent = "docker tag app localhost:5000/app";
  }
  for (const copy of mac.querySelectorAll(".copy")) {
    copy.onclick = async () => {
      const use = copy.querySelector("use");
      await navigator.clipboard.writeText(copy.previousElementSibling.textContent);
      use.setAttribute("href", "#i-check");
      setTimeout(() => use.setAttribute("href", "#i-copy"), 1500);
    };
  }
  accessSwitch(box.querySelector(".access"), name);
  box.querySelector(".access .text span").textContent = `Allow programs outside the workspace to use ${name === "k3s" ? "the cluster" : title}`;
  const auto = box.querySelector(".auto input");
  box.querySelector(".auto .text span").textContent = `Start ${{ k3s: "k3s", registry: "the registry" }[name] ?? title} when this workspace starts`;
  auto.onchange = async () => {
    const w = now;
    w.failed[name] = "";
    try {
      await call("SetAutoStart", w.id, name, auto.checked);
      w.autoStart[name] = auto.checked;
    } catch (error) {
      w.failed[name] = sentence(reason(error));
    }
    if (w === now) drawAddons();
  };
  $("host").before(box);
  addonTabs[name] = tabbed(box, { element, changed: (tab) => { if (name === "docker" && tab === "options" && now) loadConfig(now); } });
}

// The sections of the screens about one workspace.
const sheet = Object.fromEntries(scoped.map((name) => [name, sheets($(name), { element, icon })]));
const ways = tabbed(pathsForm, { element });

// --- the configuration of Docker ---

const configBox = document.querySelector(".addon[data-name=docker] .config");
const configText = configBox.querySelector("textarea");
const configProblem = configBox.querySelector(".problem");
const configResult = configBox.querySelector(".result");
const configRestore = configBox.querySelector(".restore");
let configOf = null; // the workspace whose text is shown

configText.oninput = () => { configResult.textContent = ""; };
configBox.onsubmit = (event) => {
  event.preventDefault();
  const up = ["running", "starting"].includes(now.addons?.docker?.state);
  changeConfig(up ? "Restarting Docker with the new settings…" : "", up ? "Saved, and Docker runs with it" : "Saved for the next start of Docker", "SetDockerConfig", configText.value);
};
configRestore.onclick = () => changeConfig("Starting Docker with the earlier settings…", "Docker runs with the earlier settings", "RestoreDockerConfig");

async function loadConfig(w) {
  configOf = w;
  const c = await call("DockerConfig", w.id).catch(() => null);
  if (!c || w !== now) return;
  configText.value = c.text || "{\n}";
  configRestore.hidden = !c.known || c.worked === c.text;
  configProblem.hidden = true;
  configResult.textContent = "";
}

async function changeConfig(busy, done, method, ...args) {
  const w = now;
  w.failed.docker = "";
  w.busy.docker = busy;
  drawAddons();
  let problem = "";
  try {
    await call(method, w.id, ...args);
  } catch (error) {
    problem = sentence(reason(error));
  }
  w.busy.docker = "";
  await refreshAddons(w);
  if (w !== now) return;
  if (!problem) await loadConfig(w);
  else { // keep what was typed, and offer the way back if it was saved
    const c = await call("DockerConfig", w.id).catch(() => null);
    configRestore.hidden = !c?.known || c.worked === c.text;
  }
  configProblem.textContent = problem;
  configProblem.hidden = !problem;
  configResult.textContent = problem ? "" : done;
}

function drawConfig() {
  const { addons, busy } = now;
  const state = addons?.docker?.state;
  configBox.hidden = !state || state === "absent";
  if (!configBox.hidden && addonTabs.docker.shown() === "options" && configOf !== now) loadConfig(now);
  const save = configBox.querySelector(".primary");
  save.disabled = configRestore.disabled = Boolean(busy.docker) || Boolean(addons?.jobs?.docker?.busy);
  const up = state === "running" || state === "starting";
  save.textContent = up ? "Save and restart Docker" : "Save";
  save.title = up ? "This stops all running containers" : "";
  if (up && !configResult.textContent) configResult.textContent = "Restarting stops all running containers.";
  if (!up && configResult.textContent.startsWith("Restarting")) configResult.textContent = "";
}

// --- the version of k3s ---

const versionBox = document.querySelector(".addon[data-name=k3s] .version");
const versionList = versionBox.querySelector("select");
const versionButton = versionBox.querySelector("button");
versionList.onchange = () => calm(); // a question is about one version
versionButton.onclick = () => {
  const v = now.versions.versions.find((v) => v.version === versionList.value);
  if (v.reset && !versionButton.classList.contains("sure")) { // it deletes data, so ask
    versionButton.classList.add("sure");
    versionButton.textContent = "Delete the cluster?";
    clearTimeout(versionButton.timer);
    versionButton.timer = setTimeout(calm, 4000);
    return;
  }
  calm();
  addon("k3s", v.reset ? "reset" : "version", v.version);
};
function calm() {
  clearTimeout(versionButton.timer);
  versionButton.classList.remove("sure");
  drawVersion();
}

async function loadVersions(w) {
  try {
    w.versions = await call("K3sVersions", w.id);
  } catch { /* try again with the next refresh */ }
  if (w === now) drawVersions();
}

function drawVersions() {
  const { versions: v, addons, busy, id } = now;
  versionBox.hidden = !v || !running() || !addons || Boolean(busy.k3s) || Boolean(addons.jobs?.k3s?.busy) || !v.versions.length;
  if (versionBox.hidden) return;
  const key = JSON.stringify([id, v]);
  if (versionList.dataset.key !== key) { // keep an open list and its choice
    versionList.dataset.key = key;
    versionList.replaceChildren(...v.versions.map(({ version, channels }) => {
      const notes = [version === v.installed && "installed", ...channels].filter(Boolean);
      const option = element("option", "", notes.length ? `${version} (${notes.join(", ")})` : version);
      option.value = version;
      return option;
    }));
    versionList.value = v.installed || v.versions.find((x) => x.channels.includes("stable"))?.version || v.versions[0].version;
    calm();
  }
  drawVersion();
}

function drawVersion() {
  const { versions: list, addons } = now;
  const v = list?.versions.find((v) => v.version === versionList.value);
  if (!v || versionButton.classList.contains("sure")) return;
  const absent = addons?.k3s?.state === "absent";
  versionButton.hidden = !absent && v.version === list.installed;
  versionButton.disabled = false;
  versionButton.textContent = absent ? "Install this version" : v.reset ? "Start a fresh cluster" : "Upgrade";
  versionBox.querySelector(".note").textContent = v.reset ? `${v.reset}. A fresh cluster deletes this one with all its data.`
    : list.problem ? `${sentence(list.problem)}.` : "";
}

// --- the default of this Mac ---

let macDefault = null;
const hostSwitch = $("host").querySelector("input");
let hostTrouble = "";
hostSwitch.onchange = async () => {
  const w = now;
  hostSwitch.disabled = true;
  hostTrouble = "";
  try {
    await on("", "SetHostDefault", hostSwitch.checked ? w.id : "");
  } catch (error) {
    hostTrouble = sentence(reason(error));
  }
  hostSwitch.disabled = false;
  await loadHost();
};

async function loadHost() {
  try {
    macDefault = await on("", "HostDefault");
  } catch { /* keep what is shown */ }
  drawHost();
}

function drawHost() {
  sheet.addons.offer("host", !now.host); // it is about the commands of this Mac
  if (!macDefault || now.host) return;
  const ours = macDefault.workspace === now.id;
  if (!hostSwitch.disabled) hostSwitch.checked = ours;
  const other = !ours && workspaces.find((w) => w.id === macDefault.workspace);
  sheet.addons.hint("host", ours ? "Use this workspace" : other ? `Use ${other.name}` : "Own default", ours);
  $("host-note").textContent = hostTrouble || (other
    ? `The workspace ${other.name} is in use. Switching this on takes its place.`
    : "While they run here, they are the default in Mac terminals. This also allows this Mac to use them. After that, the previous default is back.");
  $("host-note").classList.toggle("bad", Boolean(hostTrouble));
  const row = (command, name, part) => {
    const text = part.problem ? sentence(part.problem)
      : part.ours ? `Uses this workspace now.${part.previous ? ` Goes back to ${part.previous} after that.` : ""}`
      : now.access && !now.access[name] ? "Not allowed: switch it on under Connect."
      : now.addons?.[name]?.state === "running" && part.current ? `Uses ${part.current}, which was chosen on this Mac.`
      : `Uses ${part.current || "no context"} until ${{ docker: "Docker", k3s: "k3s" }[name]} runs here.`;
    return item(command, text, part.problem ? "failing" : part.ours ? "ok" : "");
  };
  $("host").querySelector(".items").replaceChildren(...(ours ? [row("docker", "docker", macDefault.docker), row("kubectl", "k3s", macDefault.kube)]
    : [["docker", macDefault.docker], ["kubectl", macDefault.kube]].filter(([, p]) => p.problem).map(([c, p]) => row(c, "", p))));
}

async function refreshAddons(w = now) {
  if (running(w)) {
    try {
      w.addons = await call("AddOns", w.id);
    } catch { /* the guest is going away, or is busy: keep what is shown */ }
    w.access = w.addons?.access ?? w.access; // the command line can change it too
    if (w.addons?.k3s.state !== "running") { w.ports = null; w.portNote = ""; }
    else if (shown === "addons") { if (w === now) drawAddons(); await loadPorts(w); }
    if (shown === "addons") loadVersions(w);
  } else {
    w.ports = null;
    w.versions = null;
  }
  if (shown === "addons") loadHost();
  if (w === now) drawAddons();
}

function item(title, detail, className, buttons = []) {
  const li = element("li", className);
  const text = element("span", "text");
  text.append(element("span", "", title), element("small", "", detail));
  text.title = `${title}\n${detail}`;
  li.append(text, ...buttons);
  return li;
}

function containerItem(c) {
  const w = now;
  const act = (action) => call("Container", w.id, action, c.name)
    .catch((error) => { w.failed.docker = reason(error); }).then(() => refreshAddons(w));
  const toggle = element("button", "", c.running ? "Stop" : "Start");
  toggle.setAttribute("aria-label", `${toggle.textContent} ${c.name}`);
  toggle.onclick = () => { toggle.disabled = true; act(c.running ? "stop" : "start"); };
  const remove = iconButton("trash", `Remove ${c.name}`);
  sure(remove, "Remove?", () => act("remove"));
  const ports = c.ports ? ` · ${c.ports.replace(/, \[::\]:\S+/g, "").replaceAll("0.0.0.0:", "")}` : "";
  return item(c.name, `${c.status}${ports} · ${c.image}`, c.running ? "ok" : "", [toggle, remove]);
}

function imageItem(image) {
  const w = now;
  const remove = iconButton("trash", `Delete ${image}`);
  sure(remove, "Delete?", () => call("DeleteImage", w.id, image)
    .catch((error) => { w.failed.registry = sentence(reason(error)); }).then(() => refreshAddons(w)));
  const li = item(image, "", "", [remove]);
  li.querySelector("small").remove();
  return li;
}

function drawAddons() {
  const { addons, busy: own, failed: ownFailed, autoStart } = now;
  drawVersions();
  drawHost();
  drawTailscale();
  drawConfig();
  for (const box of document.querySelectorAll(".addon")) {
    const { name } = box.dataset;
    const a = addons?.[name];
    sheet.addons.offer(name, !addons || Boolean(a)); // a guest image from before this add-on
    const get = (selector) => box.querySelector(selector);
    const state = a?.state;
    const job = running() ? addons?.jobs?.[name] : null; // the app starts it with the workspace
    const busy = { [name]: own[name] || (job?.busy && state !== "running" ? "Starting with the workspace…" : "") };
    const failed = { [name]: ownFailed[name] || (job?.failed ? `It did not start with the workspace: ${job.failed}` : "") };
    const tab = addonTabs[name];
    tab.offer("list", state === "running");
    tab.offer("ports", name === "k3s" && state === "running");
    tab.offer("options", Boolean(a) && (state !== "absent" || name === "k3s" && running() && Boolean(now.versions?.versions.length)));
    const closed = name !== "registry" && now.access && !now.access[name];
    tab.offer("mac", state === "running" || name !== "registry" && Boolean(now.access));
    if (name === "registry") get(".access").hidden = true;
    else drawAccess(get(".access"), name, closed ? `Off: ${macOf()} cannot use it, only the workspace itself.` : `${sentence(macOf())} can use it.`);
    if (name !== "registry") for (const part of [get(".mac .note"), get(".mac .code")]) part.hidden = closed || state !== "running";
    get(".auto").hidden = !a || state === "absent";
    get(".auto input").checked = Boolean(autoStart?.[name]);
    const working = Boolean(busy[name]) || state === "starting";
    get(".toggle").disabled = !a || Boolean(busy[name]);
    get(".toggle").textContent = { running: "Stop", starting: "Stop", stopped: "Start" }[state] ?? "Install";
    get(".toggle").classList.toggle("primary", state === "absent" || state === "stopped");
    get(".remove").hidden = !a || state === "absent" || Boolean(busy[name]);
    get(".progress").hidden = !working;
    get(".note").textContent = busy[name] || failed[name] || {
      running: name === "registry" ? `${a?.version ? `Version ${a.version} · ` : ""}localhost:5000 · ${several(a?.images?.length, "image")}`
        : name === "docker"
        ? `Version ${a?.version} · ${several(a?.containers?.length, "container")}${a?.shared === false && addons.k3s?.state !== "absent" ? ". Shares its images with k3s once its old containers are deleted and it restarts" : ""}`
        : `Version ${a?.version || a?.nodes?.[0]?.version || "unknown"} · ${several(a?.pods?.length, "pod")}`,
      starting: "Starting…",
      stopped: "Stopped. Its data is kept.",
      absent: addonTexts[name].absent,
    }[state] || (running() ? "Checking…" : "Start the workspace to use this.");
    get(".note").classList.toggle("bad", Boolean(failed[name]) && !busy[name]);
    if (!get(".items .sure")) {
      get(".items").replaceChildren(...(state !== "running" ? [] : name === "registry"
        ? a.images.flatMap((i) => i.tags.map((tag) => imageItem(`${i.name}:${tag}`)))
        : name === "docker"
        ? a.containers.map(containerItem)
        : a.pods.map((p) => item(p.name, `${p.status} · ${p.namespace}`, p.ok ? "ok" : /^(Pending|ContainerCreating|PodInitializing|Running)$/.test(p.status) ? "" : "failing"))));
    }
    get(".none").hidden = Boolean(get(".items").children.length);
    get(".none").textContent = addonTexts[name].none;
    if (name !== "registry") get(".mac .note").textContent = `Use it from a terminal of ${macOf()}:`;
    sheet.addons.hint(name, busy[name] ? "Working…" : { running: "Running", starting: "Starting", stopped: "Stopped", absent: "Not installed" }[state] ?? (running() ? "Checking…" : ""), state === "running");
    if (name !== "registry") get(".mac code").textContent = name === "docker"
      ? `export DOCKER_HOST='${addons?.dockerHost}'` : `export KUBECONFIG='${addons?.kubeconfig}'`;
  }
  drawPorts();
  const up = ["docker", "k3s", "registry"].filter((n) => addons?.[n]?.state === "running").map((n) => ({ docker: "Docker", k3s: "k3s", registry: "registry" }[n]));
  $("addon-state").classList.toggle("on", up.length > 0);
  $("addon-state").lastElementChild.textContent = up.join(", ") || "No containers";
}

// --- ports of the cluster ---

async function loadPorts(w) {
  try {
    w.ports = await call("Ports", w.id);
    w.noPorts = "";
  } catch (error) {
    w.noPorts = sentence(reason(error));
  }
}

const forwardRows = new Map();
const targetRows = new Map();
const portsBox = document.querySelector(".addon[data-name=k3s] .ports");

// change opens or closes a port and shows the result.
async function changePort(w, method, ...args) {
  w.portNote = "";
  try {
    await call(method, w.id, ...args);
    return true;
  } catch (error) {
    w.portNote = sentence(reason(error));
    return false;
  } finally {
    await loadPorts(w);
    if (w === now) drawPorts();
  }
}

function forwardRow(f) {
  const w = now;
  const address = `127.0.0.1:${f.local}`;
  const url = f.scheme ? `${f.scheme}://${address}` : address;
  const open = element("button", "", "Open");
  open.setAttribute("aria-label", `Open ${url} in a browser tab`);
  open.hidden = f.scheme !== "http"; // a cluster signs its own certificates, which a tab refuses
  open.onclick = () => openBrowser(url);
  const copy = iconButton("copy", `Copy ${url}`);
  copy.onclick = async () => {
    await navigator.clipboard.writeText(url);
    copy.replaceChildren(icon("check"));
    setTimeout(() => copy.replaceChildren(icon("copy")), 1500);
  };
  const stop = element("button", "", "Stop");
  stop.setAttribute("aria-label", `Stop forwarding ${address}`);
  stop.onclick = () => { stop.disabled = true; changePort(w, "StopForward", f.local); };
  const li = item(address, "", "", [open, copy, stop]);
  return { li, detail: li.querySelector("small") };
}

function targetRow({ heading, target }) {
  if (heading) return { li: element("li", "group", heading) };
  const w = now;
  const local = element("input");
  local.inputMode = "numeric";
  local.maxLength = 5;
  local.placeholder = target.port;
  local.title = "Port on this Mac. If empty, the same port, or a free one if that is in use.";
  local.setAttribute("aria-label", `Port on this Mac for ${target.name}, port ${target.port}`);
  const go = element("button", "", "Forward");
  go.setAttribute("aria-label", `Forward ${target.name}, port ${target.port}`);
  go.onclick = async () => {
    const text = local.value.trim();
    if (text && !(/^\d+$/.test(text) && +text >= 1 && +text <= 65535)) {
      w.portNote = "A port is a number from 1 to 65535";
      drawPorts();
      local.focus();
      return;
    }
    go.disabled = true;
    if (await changePort(w, "Forward", target, Number(text))) local.value = "";
    go.disabled = false;
  };
  local.onkeydown = (event) => { if (event.key === "Enter" && !go.disabled) go.click(); };
  const detail = `${sentence(target.kind)} · port ${target.port}${target.label ? ` · ${target.label}` : ""}`;
  return { li: item(target.name, detail, "", [local, go]) };
}

function drawPorts() {
  const { id, ports, addons } = now;
  const problem = now.portNote || now.noPorts;
  if (addons?.k3s?.state !== "running") return;
  const note = portsBox.querySelector(".note");
  note.textContent = problem || (!ports ? "Looking for services and pods…"
    : ports.ports.length ? `Only programs on ${macOf()} can use a forwarded port.` : "No service or running pod has a TCP port yet.");
  note.classList.toggle("bad", Boolean(problem));
  const target = (p) => `${id} ${p.kind} ${p.namespace} ${p.name} ${p.port} ${p.label ?? ""}`;
  sync(portsBox.querySelector(".forwards"), forwardRows, ports?.forwards ?? [], (f) => `${f.local} ${target(f)}`, forwardRow, (row, f) => {
    row.detail.textContent = f.problem || `${sentence(f.kind)} ${f.namespace}/${f.name}, port ${f.port}`;
    row.li.classList.toggle("failing", Boolean(f.problem));
    row.detail.parentElement.title = row.detail.textContent;
  });
  const rows = [];
  const system = (p) => p.namespace.startsWith("kube-"); // last, as few people need it
  for (const p of [...(ports?.ports ?? [])].sort((a, b) => system(a) - system(b))) {
    if (rows.at(-1)?.target.namespace !== p.namespace) rows.push({ heading: p.namespace, target: { namespace: p.namespace } });
    rows.push({ target: p });
  }
  sync(portsBox.querySelector(".targets"), targetRows, rows, (r) => (r.heading ? `${id} ${r.heading}` : target(r.target)), targetRow, () => {});
}

async function addon(name, action, version) {
  const w = now;
  w.failed[name] = "";
  w.busy[name] = {
    start: w.addons?.[name]?.state === "absent" ? "Installing. This can take a few minutes…" : "Starting…",
    stop: "Stopping…", remove: "Removing the program and its data…",
    version: `Downloading and starting ${version}…`, reset: `Downloading ${version}, then starting a fresh cluster…`,
  }[action];
  drawAddons();
  try {
    if (version) await call("SetK3sVersion", w.id, version, action === "reset");
    else await call("AddOn", w.id, name, action);
    if (action === "remove") w.autoStart[name] = false;
  } catch (error) {
    w.failed[name] = reason(error);
  }
  w.busy[name] = "";
  refreshAddons(w);
}
setInterval(() => { if (!document.hidden && now && (shown === "addons" || shown === "desk")) refreshAddons(); }, 10000);

const resourceScreen = resources({
  call, on, several, element, iconButton, sure, workspaces,
  hint: (text) => sheet.sandbox.hint("snapshots", text),
  reason: (error) => sentence(reason(error)),
  current: () => now,
  isShown: () => shown === "resources",
  added: (info) => { known(info); drawWorkspaces(); },
  titled: drawTitle,
});

const projectScreen = projects({
  board, project, call, element, icon, iconButton, sure, workspaces,
  servers: () => hosts.filter((h) => h.state === "connected").map((h) => h.name),
  reason: (error) => sentence(reason(error)),
  app: {
    isShown: () => shown === "projects",
    cover: () => active?.hide?.(), // a page is a native view, which would cover a dialog
    uncover: () => { if (shown === "desk") active?.show(); },
    browse: (url) => Browser.OpenURL(url), // where the user is signed in
    start,
    create: (host, name) => on(host, "Create", name),
    added: (info) => { const w = known(info); drawWorkspaces(); return w; },
    go: (w, name = "") => { selectWorkspace(w, name); view("desk"); if (running(w) && !tabs.some(here)) openShell(); },
    async opened(w, p, command, go) {
      await refreshProjects(w);
      if (!go) return;
      selectWorkspace(w, p.name);
      view("desk");
      if (command || !tabs.some(here)) openShell(command);
    },
  },
});
$("from-project").onclick = () => { closeCreate(); projectScreen.create(); };

// --- wiring ---

$("disconnect").onclick = () => call("Disconnect", now.id);
$("login").onclick = () => openBrowser(now.wifi.login);
$("browse").onclick = () => openBrowser();
$("add").onclick = newTerminal;
$("add-local").onclick = newLocalTerminal;
$("split-right").onclick = () => split(false);
$("split-down").onclick = () => split(true);
$("scan").onclick = scan;
$("power").onclick = () => (running() || paused() ? stop() : start());
$("pause").onclick = () => hold();
$("retry").onclick = () => meet() || (frozen() ? hold() : usable() ? openShell() : now.status.state === "away" ? remotes("Retry", now.host).catch(() => {}) : start());
for (const field of form.elements) field.addEventListener("input", settingsChanged);
form.onsubmit = (event) => { event.preventDefault(); start(); };
const isMac = /Mac/.test(navigator.platform);
addEventListener("keydown", (event) => {
  // On a PC, Ctrl+Shift is for ⌘ and Ctrl+Shift+Alt for ⇧⌘: a shell needs Ctrl.
  const { ctrlKey, metaKey, altKey } = event;
  if (document.querySelector("dialog[open]")) return;
  if (isMac ? !metaKey || ctrlKey : !ctrlKey || metaKey || !event.shiftKey && !altKey) return;
  const shift = isMac ? event.shiftKey : altKey;
  const moves = event.key.startsWith("Arrow");
  const key = event.key.toLowerCase();
  let does;
  if (isMac ? altKey : moves) does = moves && shown === "desk" && active?.shell && (() => moveFocus(event.key));
  else if (key === "d") does = shown === "desk" && active?.shell && (() => split(shift));
  else if (key === "t") does = shift ? newLocalTerminal : newTerminal;
  else if (!shift) does = { b: () => openBrowser() }[key];
  const term = shown === "desk" && active?.shell && active.pane?.term;
  if (!isMac && !shift && term && document.activeElement?.closest(".terminal, .xterm, .pane")) {
    if (key === "c" && term.hasSelection()) does = () => navigator.clipboard.writeText(term.getSelection());
    if (key === "v") does = () => navigator.clipboard.readText().then((text) => term.paste(text));
  }
  if (!does) return;
  event.preventDefault();
  event.stopPropagation(); // the terminal would take it
  if (!event.repeat || event.altKey) does();
}, true);

// What the command line changed.
Events.On("list", async () => {
  if (!now) return;
  const list = await on("", "List");
  for (const info of list) known(info);
  for (const w of workspaces.filter((w) => !w.host)) if (!list.some((o) => o.id === w.id)) gone(w);
  drawWorkspaces();
});
// --- the workspaces of servers ---

const computerScreen = computers({
  element, icon, iconButton, sure, sentence,
  reason: (error) => sentence(reason(error)),
  isShown: () => shown === "computers",
  servers: () => hosts,
  count: (host) => workspaces.filter((w) => w.host === host).length,
  open: (host) => {
    const w = workspaces.find((o) => o.host === host && running(o)) ?? workspaces.find((o) => o.host === host);
    if (w) { selectWorkspace(w); view("desk"); }
  },
});

// look asks a server for its workspaces, and shows them as they are now.
async function look(host) {
  let got;
  try {
    got = await remotes("Look", host);
  } catch { return; /* gone again, which an event tells */ }
  if (hosts.find((h) => h.name === host)?.state !== "connected") return;
  const list = got.list ?? [];
  for (const info of list) {
    const w = known(info);
    if (w.status.state !== "away") { w.name = info.name; continue; }
    const { name, settings, net, autoStart, access, identity, sshConfig } = record(info); // what changed in the meantime
    Object.assign(w, { name, settings, net, autoStart, access, identity, sshConfig });
    if (w === now) { fillSettings(); fillNetwork(); }
  }
  for (const w of workspaces.filter((w) => w.host === host)) {
    if (!list.some((o) => o.id === w.id)) { gone(w); continue; }
    const state = got.states?.find((s) => s.workspace === w.id);
    if (w.status.state === "away" || state && state.status.state !== w.status.state) {
      const next = state?.status ?? { state: "stopped" };
      showStatus(w, next);
    }
    if (state?.wifi && JSON.stringify(state.wifi) !== JSON.stringify(w.wifi)) showWiFi(w, state.wifi);
  }
  drawWorkspaces();
  computerScreen.draw();
}

function showHosts(next) {
  const before = hosts;
  hosts = next ?? [];
  for (const w of [...workspaces]) {
    const h = hosts.find((o) => o.name === w.host);
    if (w.host && !h) gone(w);
    else if (w.host && h.state !== "connected" && w.status.state !== "away") showStatus(w, { state: "away" });
  }
  for (const mac of [...macs.values()]) {
    if (!mac.host || hosts.some((h) => h.name === mac.host)) continue;
    for (const tab of tabs.filter((t) => t.w === mac)) closeTab(tab, true);
    macs.delete(mac.host);
    if (onMac === mac) selectWorkspace(now);
  }
  for (const h of hosts) if (h.state === "connected" && before.find((o) => o.name === h.name)?.state !== "connected") look(h.name);
  drawWorkspaces();
  if (now) drawStatus();
  computerScreen.draw();
}
Events.On("remotes", ({ data }) => showHosts(data));
Events.On("remote-list", ({ data }) => look(data));
Events.On("links", () => computerScreen.links());
Events.On("projects", ({ data }) => {
  const w = find(data.workspace);
  if (w) refreshProjects(w);
  if (shown === "projects") projectScreen.show();
});
Events.On("addons", ({ data }) => { const w = find(data.workspace); if (w) refreshAddons(w); });
const find = (id) => workspaces.find((w) => w.id === id);
Events.On("status", ({ data }) => { const w = find(data.workspace); if (w) showStatus(w, data.status); });
Events.On("wifi", ({ data }) => { const w = find(data.workspace); if (w) showWiFi(w, data.wifi); if (w === now) refreshNetwork(); });

Events.On("close-tab", () => { if (shown === "desk" && active) closeTab(active); });
for (const [name, step, app] of [["in", 1, "ZoomIn"], ["out", -1, "ZoomOut"], ["reset", 0, "ZoomReset"]]) {
  Events.On("zoom-" + name, () => { if (shown === "desk" && active?.zoom) active.zoom(step); else Window[app](); });
}
const openQuick = quickOpen($("quick"), {
  element, icon, open: openDoc, reason: (error) => sentence(reason(error)),
  cover: () => active?.hide?.(), uncover: () => active?.resize?.(),
});
const onDesk = (does) => () => { if (shown === "desk" && now && !document.querySelector("dialog[open]")) does(); };
Events.On("open-file", onDesk(() => { if (onMac || running()) openQuick(sourceHere()); }));
Events.On("save-tab", onDesk(() => active?.save?.()));
Events.On("find-tab", onDesk(() => active?.find?.()));
Events.On("address-tab", onDesk(() => (active?.address ? active.address() : openBrowser())));
Events.On("reload-tab", () => { if (shown === "desk") active?.reload?.(); });

await init();
await browser("Reset");
workspaces.push(...(await on("", "List")).map(record));
const { states, first } = await on("", "Now");
for (const s of states) Object.assign(find(s.workspace) ?? {}, { status: s.status, wifi: s.wifi });
for (const w of workspaces) if (running(w)) w.applied = applying(w);
try { // settings from before there were workspaces
  const old = JSON.parse(localStorage.getItem("settings"));
  if (old) workspaces[0].settings = old;
  localStorage.removeItem("settings");
} catch { /* unreadable: keep the defaults */ }
view("desk");
selectWorkspace(workspaces.find((w) => running(w)) ?? workspaces[0]);
await readNeeds();
if (first) { if (!needs.step || needs.compatible) start(); }
else for (const w of workspaces) if (running(w)) { refreshProjects(w); if (w === now) { refreshAddons(); openShell(); } }
showHosts(await remotes("List").catch(() => []));
