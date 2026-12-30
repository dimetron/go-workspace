// The screen with the network rules of a workspace: all its programs, what each
// connected to and when, and the rules about it.

import { classify, networkOf, networks } from "./networks.js";

const all = "*"; // selects all programs; "" is one that is not known
const minutes = 60; // that the chart shows
const maxRows = 500;

export function networkRules({ call, on, element, icon, iconButton, several, reason, current, isShown, appName, amount, verdictSwitch, changeRule, changeDefault, keepRules, sync }) {
  const root = document.getElementById("netrules");
  const part = (name) => root.querySelector(`[data-part=${name}]`);
  const form = root.querySelector("form");
  let of = null; // the workspace that all below is about
  let programs = [], history = [], open = new Set(), noHistory = "";
  let picked = { app: all, host: "" };
  let filter = "all", page = "history", network = ""; // "" is any
  let interfaces = [], asked = 0; // those of its computer, for the local subnets
  const networkRows = new Map();
  let appRows = new Map(), momentRows = new Map(), ruleRows = new Map(), domainRows = new Map(), fileRows = new Map(), processRows = new Map();
  let details = null, noDetails = ""; // of the program that is picked

  const policy = () => of.net.policy;
  const tell = (text) => { part("note").textContent = text; part("note").hidden = !text; };
  const bytes = (u) => [u.received && `${amount(u.received)} down`, u.sent && `${amount(u.sent)} up`].filter(Boolean).join(", ");
  const ruleFor = (app, host) => policy().rules.find((r) => r.app === app && r.host === host);

  async function change(action) {
    const w = of;
    try {
      await action(w);
      if (w === of) tell("");
    } catch (error) {
      if (w === of) tell(reason(error));
    }
    if (w === of) { draw(); load(); }
  }
  const setRule = (app, host, allow) => change((w) => changeRule(w, app, host, allow));

  // entries joins the programs that connected with those that only rules name.
  function entries() {
    const byApp = new Map(programs.map((p) => [p.app, { ...p, key: p.app, hosts: [...p.hosts] }]));
    const nothing = { allowed: 0, denied: 0, sent: 0, received: 0, last: "" };
    const every = { ...nothing, key: all, app: "", hosts: [] };
    for (const r of policy().rules) {
      let p = every;
      if (r.app) {
        const own = ruleFor(r.app, "");
        p = byApp.get(r.app) ?? { ...nothing, key: r.app, app: r.app, hosts: [], allow: own ? own.allow : !policy().deny, rule: Boolean(own) };
        byApp.set(r.app, p);
      }
      if (r.host && !p.hosts.some((h) => h.host === r.host)) p.hosts.push({ ...nothing, host: r.host, address: "", ports: [], allow: r.allow, rule: true });
    }
    const list = [...byApp.values()].sort((a, b) => appName(a.app).localeCompare(appName(b.app)) || a.app.localeCompare(b.app));
    for (const p of [every, ...list]) {
      p.hosts = p.hosts.map((h) => ({ ...h, network: classify(h.host, h.address, interfaces) }))
        .sort((a, b) => networkOf(a.network.id).place - networkOf(b.network.id).place || a.host.localeCompare(b.host));
    }
    return [every, ...list];
  }

  const inNetwork = (o) => !network || o.network.id === network;
  const about = ({ id, detail }) => networkOf(id).name + (detail ? ` (${detail})` : "");
  function pickNetwork(id) { network = id; draw(); }

  // grouped puts the name of each network above its hosts, if there are several.
  function grouped(hosts) {
    if (new Set(hosts.map((h) => h.network.id)).size < 2) return hosts;
    return hosts.flatMap((h, i) => (h.network.id === hosts[i - 1]?.network.id ? [h] : [{ heading: networkOf(h.network.id) }, h]));
  }
  function heading({ name, about }) {
    const li = element("li", "group", name);
    li.title = about;
    return { li, update() {} };
  }

  // unused is the button that removes a rule which is all that keeps its entry in the list.
  function unused(app, host) {
    const b = iconButton("trash", `Remove the rule for ${[app && appName(app), host].filter(Boolean).join(" to ")}`);
    b.classList.add("unused");
    b.onclick = () => setRule(app, host, null);
    return b;
  }
  const connected = (u) => Boolean(u.last);

  // --- the list of programs ---

  function select(app, host = "") {
    if (app !== picked.app) { details = null; noDetails = ""; }
    picked = { app, host };
    draw();
    if (page === "program") load();
    part("scroll").scrollTop = 0;
  }

  function appRow(key, app) {
    const li = element("li", "program");
    const line = element("div", "line"), pick = element("button", "pick"), twist = icon("chevron");
    twist.classList.add("twist");
    const text = element("span", "text"), details = element("small"), list = element("ul"), hosts = new Map();
    text.append(element("b", "", key === all ? "All programs" : appName(app)), details);
    pick.append(twist, text);
    pick.title = key === all ? "All connections, and the rules for any program" : app || "It ended before it could be identified, or sends without connecting";
    line.append(pick);
    const control = key === all ? null : verdictSwitch(app, "", setRule);
    const remove = unused(app, "");
    if (control) line.append(remove, control.box);
    li.append(line, list);
    pick.onclick = () => {
      if (picked.app === key && !picked.host && open.has(key)) open.delete(key);
      else open.add(key);
      select(key);
    };
    return {
      li,
      update(p, { hosts: shown, forced, twin }) {
        const isOpen = open.has(key) || forced;
        pick.setAttribute("aria-expanded", isOpen);
        line.classList.toggle("on", picked.app === key && !picked.host);
        details.textContent = [twin && app, key === all ? several(p.hosts.length, "rule") + " for any program" : several(p.hosts.length, "host"), p.denied && `${p.denied} denied`].filter(Boolean).join(", ");
        li.classList.toggle("busy", Date.now() - Date.parse(p.last) < 2500);
        control?.update(p);
        remove.hidden = !p.rule || connected(p) || p.hosts.length > 0;
        list.hidden = !isOpen;
        if (isOpen) sync(list, hosts, grouped(shown), (h) => (h.heading ? `\n${h.heading.id}` : h.host), (h) => (h.heading ? heading(h.heading) : hostRow(key, app, h.host)), (row, h) => row.update(h));
      },
    };
  }

  function hostRow(key, app, host) {
    const li = element("li", "line"), pick = element("button", "pick"), text = element("span", "text"), details = element("small");
    text.append(element("span", "", host), details);
    pick.append(text);
    pick.onclick = () => select(key, host);
    const control = verdictSwitch(app, host, setRule);
    const remove = unused(app, host);
    li.append(pick, remove, control.box);
    return {
      li,
      update(h) {
        details.textContent = [h.ports.slice(0, 3).join(", "), bytes(h), h.denied && `${h.denied} denied`].filter(Boolean).join(", ") || (key === all ? "Any program" : "No connections yet");
        pick.title = `${host}${h.address && h.address !== host ? `, ${h.address}` : ""}\n${about(h.network)}`;
        li.classList.toggle("on", picked.app === key && picked.host === host);
        li.classList.toggle("denied", !h.allow);
        li.classList.toggle("busy", Date.now() - Date.parse(h.last) < 2500);
        control.update(h);
        remove.hidden = !h.rule || connected(h);
      },
    };
  }

  // --- rules for a whole domain ---

  const isName = (host) => /[a-z]/i.test(host) && !/[:/]/.test(host);

  // above lists the domains that a host is in, the closest first. Endings below
  // which anyone can have a name, such as com or co.uk, are no domain of anybody.
  function above(host) {
    if (!isName(host)) return [];
    const labels = host.split("."), out = [];
    for (let i = 1; i <= labels.length - 2; i++) out.push(labels.slice(i).join("."));
    return out.filter((d) => !/^(com?|net|org|gov|edu|ac|or|ne|go)\.[a-z]{2}$/.test(d));
  }

  // verdictFor says what the rules decide about a name, like Policy.Allows.
  function verdictFor(app, name) {
    for (let d = name; d; d = d.split(".").slice(1).join(".")) {
      const r = ruleFor(app, d) ?? ruleFor("", d);
      if (r) return r.allow;
    }
    return ruleFor(app, "")?.allow ?? !policy().deny;
  }

  function domainRow(app, domain) {
    const li = element("li"), control = verdictSwitch(app, domain, setRule);
    const text = element("span", "", `*.${domain}`);
    text.title = `${domain} and all names below it, for ${app ? appName(app) : "any program"}`;
    li.append(text, control.box);
    return { li, update: () => control.update({ allow: verdictFor(app, domain), rule: Boolean(ruleFor(app, domain)) }) };
  }

  function drawDomains() {
    const app = picked.app === all ? "" : picked.app;
    // An unknown program can have no rule of its own.
    const items = above(picked.host).flatMap((domain) => (app ? [{ app, domain }, { app: "", domain }] : [{ app, domain }]));
    sync(part("domains"), domainRows, items, (i) => `${i.app}\n${i.domain}`, (i) => {
      const row = domainRow(i.app, i.domain);
      row.li.prepend(element("span", "quiet", i.app ? `${appName(i.app)} to` : "Any program to"));
      return row;
    }, (row) => row.update());
    part("domains").hidden = !items.length;
  }

  function drawPrograms(list) {
    const find = part("find").value.trim().toLowerCase();
    const wanted = { all: () => true, denied: (o) => o.denied > 0 || !o.allow, rules: (o) => o.rule }[filter];
    const names = new Map();
    for (const p of list) names.set(appName(p.app), (names.get(appName(p.app)) ?? 0) + 1);
    const shown = [];
    for (const p of list) {
      const named = !find || p.key !== all && p.app.toLowerCase().includes(find);
      const itself = p.key !== all && named && wanted(p) && (!network || p.hosts.some(inNetwork));
      const hosts = p.hosts.filter((h) => inNetwork(h) && (named || h.host.includes(find) || h.address.includes(find)) && (wanted(h) || itself));
      if (itself || hosts.length || p.key === all && !find) shown.push({ p, hosts, forced: Boolean(find) && !named || Boolean(network) && p.key !== all, twin: p.key !== all && names.get(appName(p.app)) > 1 });
    }
    sync(part("programs"), appRows, shown, (s) => s.p.key, (s) => appRow(s.p.key, s.p.app), (row, s) => row.update(s.p, s));
    part("none").hidden = shown.length > 0;
    for (const b of part("filter").children) b.setAttribute("aria-pressed", b.value === filter);
    for (const b of part("default").children) b.setAttribute("aria-pressed", policy().deny === (b.value === "deny"));
  }

  // --- history ---

  // covers reports whether a host of the list, which can be the one of a rule, is about a connection.
  function covers(host, m) {
    if (!host || m.host === host || m.address === host || m.host.endsWith("." + host)) return true;
    const [net, bits] = host.split("/");
    const number = (a) => (/^\d+(\.\d+){3}$/.test(a) ? a.split(".").reduce((n, b) => n * 256 + Number(b), 0) : null);
    const a = number(net), b = number(m.address);
    if (!bits || a === null || b === null) return false;
    const size = 2 ** (32 - bits);
    return Math.floor(a / size) === Math.floor(b / size);
  }
  const chosen = () => history.filter((m) => (picked.app === all || m.app === picked.app) && covers(picked.host, m) && inNetwork(m));

  const clock = (at, more) => new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", ...more });

  function drawChart(list) {
    const end = Math.floor(Date.now() / 60000);
    const slots = Array.from({ length: minutes }, () => ({ allowed: 0, denied: 0 }));
    for (const m of list) {
      const slot = slots[minutes - 1 - end + Math.floor(Date.parse(m.last) / 60000)];
      if (slot) { slot.allowed += m.allowed; slot.denied += m.denied; }
    }
    const top = Math.max(1, ...slots.map((s) => s.allowed + s.denied));
    const bars = part("bars");
    if (!bars.children.length) {
      bars.append(...slots.map(() => { const bar = element("i"); bar.append(element("b", "denied"), element("b", "allowed")); return bar; }));
    }
    slots.forEach((s, i) => {
      const bar = bars.children[i];
      bar.title = `${clock((end - minutes + 1 + i) * 60000)}: ${s.allowed} allowed, ${s.denied} denied`;
      [s.denied, s.allowed].forEach((n, k) => { bar.children[k].style.height = `${100 * n / top}%`; bar.children[k].hidden = !n; });
    });
    part("top").textContent = slots.some((s) => s.allowed + s.denied) ? `At most ${top} a minute` : "None";
    part("from").textContent = clock((end - minutes + 1) * 60000);
  }

  function momentRow(m) {
    const li = element("tr");
    const cells = ["", "", "host", "quiet", "", "", "number", "number"].map((c) => element("td", c));
    li.append(...cells);
    return {
      li,
      update(m) {
        const result = [m.allowed && `${m.allowed} allowed`, m.denied && `${m.denied} denied`].filter(Boolean).join(", ");
        [clock(m.last, { second: "2-digit" }), appName(m.app), m.host, networkOf(m.network.id).short ?? networkOf(m.network.id).name, m.port, result || "Ongoing", m.received ? amount(m.received) : "", m.sent ? amount(m.sent) : ""]
          .forEach((text, i) => { if (cells[i].textContent !== text) cells[i].textContent = text; });
        cells[0].title = new Date(m.last).toLocaleString();
        cells[1].title = [m.app, m.sha256 && `SHA-256 ${m.sha256}`].filter(Boolean).join("\n");
        cells[2].title = m.address && m.address !== m.host ? `${m.host}, ${m.address}` : m.host;
        cells[3].title = `${about(m.network)}: ${networkOf(m.network.id).about}`;
        cells[5].title = result ? "" : "Data of a connection that was opened earlier";
        cells[5].className = m.denied ? "refused" : m.allowed ? "allowed" : "quiet";
      },
    };
  }

  function drawHistory() {
    const list = chosen();
    drawChart(list);
    const rows = list.slice(-maxRows).reverse();
    const key = (m) => [Math.floor(Date.parse(m.last) / 60000), m.app, m.host, m.port, m.sha256].join("\n");
    sync(part("moments"), momentRows, rows, key, momentRow, (row, m) => row.update(m));
    part("moments").parentElement.hidden = !rows.length;
    part("history-note").textContent = noHistory || (!rows.length ? "No connections since the app started or the list was cleared."
      : `${list.length > maxRows ? `The latest ${maxRows} of ${list.length} entries. ` : ""}Each line is one minute. The history is kept while the app runs.`);
  }

  // --- rules ---

  // spare reports whether a rule changes nothing, as its program may do the same with any host.
  const spare = (r) => Boolean(r.app && r.host) && ruleFor(r.app, "")?.allow === r.allow
    && !policy().rules.some((o) => o.host && o.allow !== r.allow && (!o.app || o.app === r.app));

  function ruleRow(r) {
    const li = element("tr");
    const program = element("td", "", r.app ? appName(r.app) : "Any program"), host = element("td", "host", r.host || "Any host");
    program.title = r.app;
    const verdict = element("td"), note = element("td", "quiet"), end = element("td", "number");
    const control = verdictSwitch(r.app, r.host, setRule);
    verdict.append(control.box);
    const remove = iconButton("trash", `Remove the rule for ${[r.app && appName(r.app), r.host].filter(Boolean).join(" to ")}`);
    remove.onclick = () => setRule(r.app, r.host, null);
    end.append(remove);
    li.append(program, host, verdict, note, end);
    return { li, update(next) { control.update({ allow: next.allow, rule: true }); note.textContent = spare(next) ? "Same as its rule for any host" : isName(next.host) ? `Also *.${next.host}` : ""; note.title = note.textContent; } };
  }

  function drawRules(list) {
    const rules = policy().rules.filter((r) => (picked.app === all ? !picked.host || !r.app : !r.app || r.app === picked.app) && (!picked.host || !r.host || covers(r.host, { host: picked.host, address: picked.host })))
      .sort((a, b) => Boolean(a.app) - Boolean(b.app) || appName(a.app).localeCompare(appName(b.app)) || a.app.localeCompare(b.app) || a.host.localeCompare(b.host));
    sync(part("rules"), ruleRows, rules, (r) => `${r.app}\n${r.host}`, ruleRow, (row, r) => row.update(r));
    part("rules").parentElement.hidden = !rules.length;
    part("rules-note").textContent = !rules.length ? "No rules yet. The switch of a program or host adds one." : "The most specific rule decides: a host before any host, then a program before any program.";
    root.querySelector("datalist").replaceChildren(...list.filter((p) => p.app).map((p) => new Option(appName(p.app), p.app)));
    return rules.length;
  }

  // --- files and processes ---

  const origins = {
    image: () => "Same as in the image that came with the app",
    renamed: (f) => `The same file as ${f.imagePath} of the image, under another name`,
    changed: () => "Not the file that the image has at this path: it was updated or replaced",
    other: () => "Not from the image: installed or built later",
  };
  const suspicious = new Set(["renamed", "changed"]);
  const day = (at) => new Date(at).toLocaleString([], { dateStyle: "medium", timeStyle: "short" });

  function fileRow(f) {
    const li = element("li"), hash = element("div", "hash"), code = element("code", "", f.sha256 || `No hash: ${f.problem || "unknown"}`);
    hash.append(code);
    if (f.sha256) {
      const copy = iconButton("copy", "Copy the SHA-256");
      copy.onclick = () => navigator.clipboard.writeText(f.sha256);
      hash.prepend(element("span", "quiet", "SHA-256"));
      hash.append(copy);
    }
    const origin = element("small"), facts = element("small");
    li.append(hash, origin, facts);
    return {
      li,
      update(f) {
        origin.textContent = f.origin ? origins[f.origin]?.(f) ?? "" : f.sha256 && details.comparing ? "Comparing with the image…" : "";
        origin.classList.toggle("warn", suspicious.has(f.origin));
        // The files of the image have no date.
        const modified = f.modified && Date.parse(f.modified) > 0 ? `changed ${day(f.modified)}` : "";
        facts.textContent = [f.size && amount(f.size), modified, f.container && "only in containers", `used ${day(f.first)} to ${day(f.last)}`].filter(Boolean).join(", ");
      },
    };
  }

  function processRow() {
    const li = element("tr"), cells = ["", "", "", "command", ""].map((c) => element("td", c));
    li.append(...cells);
    return {
      li,
      update(p) {
        const parents = p.parents ?? [];
        [clock(p.started, { second: "2-digit" }), p.pid, p.uid === 0 ? "root" : p.uid, p.command || "Unknown", parents.map((o) => appName(o.app)).join(" < ") || "The app"]
          .forEach((text, i) => { if (cells[i].textContent !== String(text)) cells[i].textContent = text; });
        cells[0].title = new Date(p.started).toLocaleString();
        cells[3].title = [p.command, `To ${p.hosts.join(", ")}`, p.container && `Container ${p.container}`, p.file?.sha256 && `SHA-256 ${p.file.sha256}`].filter(Boolean).join("\n");
        cells[4].title = parents.map((o) => `${o.pid} ${o.app || "Unknown program"}`).join("\n");
      },
    };
  }

  function drawDetails() {
    const known = picked.app !== all && picked.app && details;
    const files = known ? details.files : [];
    const processes = known ? details.processes.filter((p) => !picked.host || p.hosts.some((host) => covers(picked.host, { host, address: host }))) : [];
    sync(part("files"), fileRows, files, (f) => f.sha256 || f.problem, fileRow, (row, f) => row.update(f));
    sync(part("processes"), processRows, processes, (p) => [p.pid, p.started, p.command, p.file?.sha256].join("\n"), processRow, (row, p) => row.update(p));
    part("processes").parentElement.hidden = !processes.length;
    part("program-note").textContent = picked.app === all ? "Pick a program to see its files and processes."
      : !picked.app ? "Nothing is known about this program. It ended before it could be identified, or several could have made the connection."
        : noDetails || (!details ? "Loading…" : !files.length ? "No process is known: it has not connected yet, or several could have made its connections."
          : `${files.length > 1 ? `${files.length} different files ran under this path. ` : ""}Linux programs have no signature, so their hashes are compared with the image of the app. A script shows as its interpreter: look at the command. Command lines come from the programs themselves, and known kinds of secrets are hidden.`);
  }

  // --- summary ---

  function drawSummary(list) {
    const p = list.find((o) => o.key === picked.app);
    const sources = picked.app === all ? list.filter((o) => o.key !== all) : [p];
    const hosts = new Map(), apps = [], byNetwork = new Map();
    const total = { allowed: 0, denied: 0, sent: 0, received: 0 };
    const add = (to, u) => { for (const k of Object.keys(total)) to[k] += u[k]; };
    for (const s of sources) {
      const own = { name: appName(s.app), title: s.app, go: () => select(s.key), allowed: 0, denied: 0, sent: 0, received: 0 };
      for (const h of s.hosts.filter((h) => covers(picked.host, h))) {
        if (h.last) {
          if (!byNetwork.has(h.network.id)) byNetwork.set(h.network.id, { hosts: new Set(), allowed: 0, denied: 0, sent: 0, received: 0 });
          byNetwork.get(h.network.id).hosts.add(h.host);
          add(byNetwork.get(h.network.id), h);
        }
        if (!inNetwork(h)) continue;
        add(own, h);
        const app = picked.app;
        if (!hosts.has(h.host)) hosts.set(h.host, { name: h.host, title: h.host, go: () => select(app, h.host), allowed: 0, denied: 0, sent: 0, received: 0 });
        add(hosts.get(h.host), h);
      }
      add(total, own);
      if (own.allowed || own.denied || own.sent || own.received) apps.push(own);
    }
    drawNetworks(byNetwork);
    const used = [...hosts.values()].filter((h) => h.allowed || h.denied || h.sent || h.received);
    part("title").textContent = picked.host || (picked.app === all ? "All programs" : appName(picked.app));
    part("path").textContent = picked.host ? (picked.app === all ? "Any program" : picked.app || "Unknown program") : picked.app === all ? `${several(apps.length, "program")}, ${several(used.length, "host")}` : picked.app;
    if (network) part("path").textContent = [part("path").textContent, networkOf(network).name].filter(Boolean).join(", ");
    part("down").textContent = amount(total.received);
    part("up").textContent = amount(total.sent);
    part("allowed").textContent = `${total.allowed.toLocaleString()} allowed`;
    part("denied").textContent = `${total.denied.toLocaleString()} denied`;
    const most = (name, items) => {
      const best = items.sort((a, b) => b.sent + b.received - a.sent - a.received || b.denied - a.denied).slice(0, 5);
      part(name).parentElement.hidden = best.length < 2;
      part(name).replaceChildren(...best.map((o) => {
        const li = element("li"), b = element("button", "pick"), text = element("span", "text");
        text.append(element("span", "", o.name), element("small", "", bytes(o) || `${o.denied} denied`));
        b.title = o.title;
        b.append(text);
        b.onclick = o.go;
        li.append(b);
        return li;
      }));
    };
    most("top-programs", apps);
    most("top-hosts", used);
    // Rules that allow do nothing as long as nothing is denied.
    part("idle").hidden = policy().deny || !policy().rules.length || policy().rules.some((r) => !r.allow);
  }

  function drawNetworks(used) {
    const select = part("network");
    if (!select.options.length) select.append(new Option("All networks", ""), ...networks.map((n) => new Option(n.name, n.id)));
    select.value = network;
    part("networks").parentElement.hidden = !used.size && !network;
    sync(part("networks"), networkRows, networks.filter((n) => used.has(n.id) || n.id === network), (n) => n.id, (n) => {
      const li = element("li"), b = element("button", "pick"), text = element("span", "text"), details = element("small");
      text.append(element("span", "", n.name), details);
      b.title = n.about;
      b.append(text);
      b.onclick = () => pickNetwork(network === n.id ? "" : n.id);
      li.append(b);
      return { li, update(u) {
        details.textContent = u ? [several(u.hosts.size, "host"), bytes(u), u.denied && `${u.denied} denied`].filter(Boolean).join(", ") : "No connections";
        b.setAttribute("aria-pressed", network === n.id);
      } };
    }, (row, n) => row.update(used.get(n.id)));
  }

  function draw() {
    if (!of || !isShown()) return;
    const list = entries();
    if (!list.some((p) => p.key === picked.app)) picked = { app: all, host: "" };
    drawPrograms(list);
    drawDomains();
    drawDetails();
    drawSummary(list);
    drawHistory();
    const n = drawRules(list);
    for (const b of part("pages").children) {
      const here = b.value === page;
      b.setAttribute("aria-selected", here);
      if (b.value === "rules") b.textContent = n ? `Rules (${n})` : "Rules";
      part("page-" + b.value).hidden = !here;
    }
  }

  // --- what the app knows ---

  const classifyHistory = () => { for (const m of history) m.network = classify(m.host, m.address, interfaces); };

  let loading = false, again = false;
  async function load() {
    if (loading) { again = true; return; }
    if (document.hidden || !isShown() || !of) return;
    loading = true;
    const w = of;
    if (Date.now() - asked > 60000) { // the Mac may have joined another network
      asked = Date.now();
      on(w.host, "MacInterfaces").then((list) => { if (w === of) { interfaces = list; classifyHistory(); draw(); } }, () => {});
    }
    try {
      const app = picked.app, wanted = page === "program" && app && app !== all;
      const [next, moments, more] = await Promise.all([call("Traffic", w.id), call("TrafficHistory", w.id).catch((error) => { if (w === of) noHistory = reason(error); return null; }),
        wanted ? call("ProgramDetails", w.id, app).catch((error) => { if (w === of && app === picked.app) noDetails = reason(error); return null; }) : null]);
      if (w === of) {
        programs = next.programs;
        history = moments ?? [];
        classifyHistory();
        if (moments) noHistory = "";
        if (more && app === picked.app) { details = more; noDetails = ""; }
        draw();
      }
    } catch { /* the workspace is gone, or its server */ }
    // Not more than once in a second, however often something changes.
    setTimeout(() => { loading = false; if (again) { again = false; load(); } }, 1000);
  }

  function show() {
    if (of !== current()) {
      of = current();
      programs = []; history = []; noHistory = ""; open = new Set(); details = null; noDetails = "";
      picked = { app: all, host: "" };
      network = ""; interfaces = []; asked = 0;
      for (const name of ["programs", "moments", "rules", "domains", "files", "processes"]) part(name).replaceChildren();
      appRows = new Map(); momentRows = new Map(); ruleRows = new Map(); domainRows = new Map(); fileRows = new Map(); processRows = new Map();
      part("find").value = "";
      form.reset();
      tell("");
    }
    draw();
    load();
  }

  part("find").oninput = draw;
  part("network").onchange = (event) => pickNetwork(event.target.value);
  for (const b of part("filter").children) b.onclick = () => { filter = b.value; draw(); };
  for (const b of part("default").children) b.onclick = () => change((w) => changeDefault(w, b.value === "deny"));
  for (const b of part("pages").children) b.onclick = () => { page = b.value; draw(); part("scroll").scrollTop = 0; if (page === "program") load(); };
  part("clear").onclick = async () => { await call("ClearTraffic", of.id).catch((error) => tell(reason(error))); details = null; load(); };
  part("export").onclick = async () => {
    try {
      const path = await on("", "ExportRules", of.name, policy());
      if (path) tell(`Saved as ${path}`);
    } catch (error) { tell(reason(error)); }
  };
  // The file is saved on this Mac, also for a workspace of another one.
  part("export-events").onclick = async () => {
    const w = of;
    try {
      const path = await on("", "SaveEvents", w.name, await call("TrafficEvents", w.id, w.name));
      if (path && w === of) tell(`Saved as ${path}`);
    } catch (error) { if (w === of) tell(reason(error)); }
  };
  form.onsubmit = (event) => {
    event.preventDefault();
    const { app, host } = form.elements;
    const allow = event.submitter?.value !== "deny";
    change(async (w) => {
      await changeRule(w, app.value.trim(), host.value.trim().toLowerCase(), allow);
      app.value = host.value = "";
      await keepRules(w); // in the form that the app keeps them in
    });
  };
  setInterval(load, 5000); // also lets the marks of activity fade
  return { show, changed: load };
}
