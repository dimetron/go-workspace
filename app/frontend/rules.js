// The screen with the network rules of a workspace: all its programs, what each
// connected to and when, and the rules about it.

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
  let filter = "all", page = "history";
  let appRows = new Map(), momentRows = new Map(), ruleRows = new Map();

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
    for (const p of [every, ...list]) p.hosts.sort((a, b) => a.host.localeCompare(b.host));
    return [every, ...list];
  }

  // --- the list of programs ---

  function select(app, host = "") {
    picked = { app, host };
    draw();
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
    if (control) line.append(control.box);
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
        list.hidden = !isOpen;
        if (isOpen) sync(list, hosts, shown, (h) => h.host, (h) => hostRow(key, app, h.host), (row, h) => row.update(h));
      },
    };
  }

  function hostRow(key, app, host) {
    const li = element("li", "line"), pick = element("button", "pick"), text = element("span", "text"), details = element("small");
    text.append(element("span", "", host), details);
    pick.append(text);
    pick.onclick = () => select(key, host);
    const control = verdictSwitch(app, host, setRule);
    li.append(pick, control.box);
    return {
      li,
      update(h) {
        details.textContent = [h.ports.slice(0, 3).join(", "), bytes(h), h.denied && `${h.denied} denied`].filter(Boolean).join(", ") || (key === all ? "Any program" : "No connections yet");
        pick.title = host + (h.address && h.address !== host ? `, ${h.address}` : "");
        li.classList.toggle("on", picked.app === key && picked.host === host);
        li.classList.toggle("denied", !h.allow);
        li.classList.toggle("busy", Date.now() - Date.parse(h.last) < 2500);
        control.update(h);
      },
    };
  }

  function drawPrograms(list) {
    const find = part("find").value.trim().toLowerCase();
    const wanted = { all: () => true, denied: (o) => o.denied > 0 || !o.allow, rules: (o) => o.rule }[filter];
    const names = new Map();
    for (const p of list) names.set(appName(p.app), (names.get(appName(p.app)) ?? 0) + 1);
    const shown = [];
    for (const p of list) {
      const named = !find || p.key !== all && p.app.toLowerCase().includes(find);
      const itself = p.key !== all && named && wanted(p);
      const hosts = p.hosts.filter((h) => (named || h.host.includes(find) || h.address.includes(find)) && (wanted(h) || itself));
      if (itself || hosts.length || p.key === all && !find) shown.push({ p, hosts, forced: Boolean(find) && !named, twin: p.key !== all && names.get(appName(p.app)) > 1 });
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
  const chosen = () => history.filter((m) => (picked.app === all || m.app === picked.app) && covers(picked.host, m));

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
    const cells = ["", "", "host", "", "", "number", "number"].map((c) => element("td", c));
    li.append(...cells);
    return {
      li,
      update(m) {
        const result = [m.allowed && `${m.allowed} allowed`, m.denied && `${m.denied} denied`].filter(Boolean).join(", ");
        [clock(m.last, { second: "2-digit" }), appName(m.app), m.host, m.port, result || "Opened earlier", m.received ? amount(m.received) : "", m.sent ? amount(m.sent) : ""]
          .forEach((text, i) => { if (cells[i].textContent !== text) cells[i].textContent = text; });
        cells[0].title = new Date(m.last).toLocaleString();
        cells[1].title = m.app;
        cells[2].title = m.address && m.address !== m.host ? `${m.host}, ${m.address}` : m.host;
        cells[4].className = m.denied ? "refused" : m.allowed ? "allowed" : "quiet";
      },
    };
  }

  function drawHistory() {
    const list = chosen();
    drawChart(list);
    const rows = list.slice(-maxRows).reverse();
    const key = (m) => [Math.floor(Date.parse(m.last) / 60000), m.app, m.host, m.port].join("\n");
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
    return { li, update(next) { control.update({ allow: next.allow, rule: true }); note.textContent = spare(next) ? "Same as its rule for any host" : ""; } };
  }

  function drawRules(list) {
    const rules = policy().rules.filter((r) => (picked.app === all ? !picked.host || !r.app : !r.app || r.app === picked.app) && (!picked.host || !r.host || r.host === picked.host))
      .sort((a, b) => Boolean(a.app) - Boolean(b.app) || appName(a.app).localeCompare(appName(b.app)) || a.app.localeCompare(b.app) || a.host.localeCompare(b.host));
    sync(part("rules"), ruleRows, rules, (r) => `${r.app}\n${r.host}`, ruleRow, (row, r) => row.update(r));
    part("rules").parentElement.hidden = !rules.length;
    part("rules-note").textContent = !rules.length ? "No rules yet. The switch of a program or host adds one." : "The most specific rule decides: a host before any host, then a program before any program.";
    root.querySelector("datalist").replaceChildren(...list.filter((p) => p.app).map((p) => new Option(appName(p.app), p.app)));
    return rules.length;
  }

  // --- summary ---

  function drawSummary(list) {
    const p = list.find((o) => o.key === picked.app);
    const sources = picked.app === all ? list.filter((o) => o.key !== all) : [p];
    const hosts = new Map(), apps = [];
    const total = { allowed: 0, denied: 0, sent: 0, received: 0 };
    const add = (to, u) => { for (const k of Object.keys(total)) to[k] += u[k]; };
    for (const s of sources) {
      const own = { name: appName(s.app), title: s.app, go: () => select(s.key), allowed: 0, denied: 0, sent: 0, received: 0 };
      for (const h of s.hosts.filter((h) => covers(picked.host, h))) {
        add(own, h);
        const app = picked.app;
        if (!hosts.has(h.host)) hosts.set(h.host, { name: h.host, title: h.host, go: () => select(app, h.host), allowed: 0, denied: 0, sent: 0, received: 0 });
        add(hosts.get(h.host), h);
      }
      add(total, own);
      if (own.allowed || own.denied || own.sent || own.received) apps.push(own);
    }
    const used = [...hosts.values()].filter((h) => h.allowed || h.denied || h.sent || h.received);
    part("title").textContent = picked.host || (picked.app === all ? "All programs" : appName(picked.app));
    part("path").textContent = picked.host ? (picked.app === all ? "Any program" : picked.app || "Unknown program") : picked.app === all ? `${several(apps.length, "program")}, ${several(used.length, "host")}` : picked.app;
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

  function draw() {
    if (!of || !isShown()) return;
    const list = entries();
    if (!list.some((p) => p.key === picked.app)) picked = { app: all, host: "" };
    drawPrograms(list);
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

  let loading = false, again = false;
  async function load() {
    if (loading) { again = true; return; }
    if (document.hidden || !isShown() || !of) return;
    loading = true;
    const w = of;
    try {
      const [next, moments] = await Promise.all([call("Traffic", w.id), call("TrafficHistory", w.id).catch((error) => { if (w === of) noHistory = reason(error); return null; })]);
      if (w === of) {
        programs = next.programs;
        history = moments ?? [];
        if (moments) noHistory = "";
        draw();
      }
    } catch { /* the workspace is gone, or its server */ }
    // Not more than once in a second, however often something changes.
    setTimeout(() => { loading = false; if (again) { again = false; load(); } }, 1000);
  }

  function show() {
    if (of !== current()) {
      of = current();
      programs = []; history = []; noHistory = ""; open = new Set();
      picked = { app: all, host: "" };
      for (const name of ["programs", "moments", "rules"]) part(name).replaceChildren();
      appRows = new Map(); momentRows = new Map(); ruleRows = new Map();
      part("find").value = "";
      form.reset();
      tell("");
    }
    draw();
    load();
  }

  part("find").oninput = draw;
  for (const b of part("filter").children) b.onclick = () => { filter = b.value; draw(); };
  for (const b of part("default").children) b.onclick = () => change((w) => changeDefault(w, b.value === "deny"));
  for (const b of part("pages").children) b.onclick = () => { page = b.value; draw(); part("scroll").scrollTop = 0; };
  part("clear").onclick = async () => { await call("ClearTraffic", of.id).catch((error) => tell(reason(error))); load(); };
  part("export").onclick = async () => {
    try {
      const path = await on("", "ExportRules", of.name, policy());
      if (path) tell(`Saved as ${path}`);
    } catch (error) { tell(reason(error)); }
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
