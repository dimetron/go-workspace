// The Projects screen: repositories with their tasks and git details, and the
// dialogs to start work on a branch in a workspace.

const states = { todo: "To do", doing: "In progress", review: "In review", done: "Done" };
const day = (iso) => new Date(iso + "T12:00").toLocaleDateString(undefined, { month: "short", day: "numeric", year: iso.startsWith(new Date().getFullYear()) ? undefined : "numeric" });

export function projects({ board, project, call, element, icon, iconButton, sure, reason, workspaces, servers, app }) {
  const $ = (id) => document.getElementById(id);
  let list = [];
  let current = null; // the ID of the selected project
  let tab = "tasks";
  let milestone = 0; // only its tasks are shown, unless it is 0
  let checkouts = [];
  const git = new Map(); // by project: { refs, requests, refsNote, requestsNote }

  const repo = (id = current) => list.find((r) => r.id === id);
  const repos = () => list.filter((r) => !r.local); // without the local tasks
  const several = (n, one, many = one + "s") => `${n} ${n === 1 ? one : many}`;
  const nameOf = (id) => workspaces.find((w) => w.id === id)?.name;
  const place = (r) => r.address.replace(/^https?:\/\/|^ssh:\/\/|^git@/g, "").replace(":", "/").replace(/\.git$/, "");
  const here = (r) => checkouts.filter((c) => c.address === place(r).toLowerCase());
  // What the next sync would send.
  const pending = (r, t) => t.synced && (t.title !== t.synced.title || (t.state === "done") !== t.synced.closed
    || (r.milestones.find((m) => m.id === t.milestone)?.name ?? "").toLowerCase() !== (t.synced.milestone ?? "").toLowerCase());

  function tell(text, bad = false) {
    $("project-note").textContent = text;
    $("project-note").classList.toggle("bad", bad);
  }

  function put(r) {
    const i = list.findIndex((o) => o.id === r.id);
    if (i < 0) list.push(r); else list[i] = r;
    draw();
  }

  // act calls the board, which answers with the changed project.
  async function act(method, ...args) {
    try {
      put(await board(method, ...args));
      tell("");
      return true;
    } catch (error) {
      tell(reason(error), true);
      return false;
    }
  }

  // --- what is loaded ---

  async function show() {
    try {
      list = await board("List");
    } catch (error) {
      tell(reason(error), true);
    }
    if (!repo()) current = list[0]?.id ?? null;
    draw();
    load();
    checkouts = await board("Checkouts").catch(() => []);
    draw();
  }

  async function load(id = current, again = false) {
    const r = repo(id);
    if (!r || r.local || (git.has(id) && !again)) return;
    const g = { refs: null, requests: null, refsNote: "Loading…", requestsNote: "Loading…" };
    git.set(id, g);
    draw();
    await Promise.all([
      board("Branches", id).then((x) => { g.refs = x; g.refsNote = ""; }, (e) => { g.refsNote = reason(e); }).then(draw),
      r.forge ? board("Requests", id).then((x) => { g.requests = x; g.requestsNote = ""; }, (e) => { g.requestsNote = reason(e); }).then(draw)
        : (g.requestsNote = "Requests are shown for GitHub and GitLab."),
    ]);
    draw();
  }

  async function sync() {
    const r = repo();
    const button = $("project-sync");
    button.disabled = true;
    $("project-progress").hidden = false;
    tell(`Syncing with ${r.forge}…`);
    try {
      put(await board("Sync", r.id));
      tell("");
    } catch (error) {
      list = await board("List").catch(() => list);
      tell(reason(error), true);
    }
    await load(r.id, true);
    checkouts = await board("Checkouts").catch(() => checkouts);
    button.disabled = false;
    $("project-progress").hidden = true;
    draw();
  }

  // --- drawing ---

  function draw() {
    if (!app.isShown() || document.querySelector("#projects .sure, #projects .dragging")) return;
    drawList();
    const r = repo();
    $("project").hidden = !r;
    $("no-project").hidden = repos().length > 0;
    if (!r) return;
    const g = git.get(r.id);
    const at = here(r);
    $("project-name").textContent = r.name;
    $("project-address").textContent = r.local ? "On this Mac, for what belongs to no repository" : place(r);
    if (r.problem) tell(r.problem, true);
    const facts = [];
    if (g?.refs) facts.push(g.refs.default || "no default branch", several(g.refs.branches.length, "branch", "branches"));
    if (g?.requests) facts.push(several(g.requests.length, "open request"));
    if (at.length) facts.push(`open in ${several(new Set(at.map((c) => c.workspace)).size, "workspace")}`);
    $("project-facts").textContent = facts.join(" · ") || g?.refsNote || "";
    $("project-create").hidden = $("project-tabs").hidden = Boolean(r.local);
    $("project-sync").hidden = !r.forge;
    $("project-sync").textContent = `Sync with ${r.forge}`;
    const waiting = r.tasks.filter((t) => pending(r, t)).length;
    $("project-synced").textContent = !r.forge ? "" : (waiting ? `${several(waiting, "change")} to send. ` : "")
      + (r.synced ? `Synced ${new Date(r.synced).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}` : "Not synced yet");
    for (const b of $("project-tabs").children) b.setAttribute("aria-pressed", b.dataset.tab === tab);
    const tasks = r.local || tab === "tasks";
    $("board").hidden = !tasks || Boolean(r.problem);
    $("git").hidden = tasks;
    if (tasks) drawBoard(r, g); else drawGit(r, g, at);
  }

  function drawList() {
    $("project-list").replaceChildren(...list.map((r) => {
      const li = element("li", "entry");
      li.classList.toggle("on", r.id === current);
      const pick = element("button", "pick");
      const text = element("span", "text");
      const open = r.tasks.filter((t) => t.state !== "done").length;
      text.append(element("span", "", r.name), element("small", "", `${r.local ? "This Mac" : r.forge || "Git"} · ${open ? several(open, "open task") : "no open tasks"}`));
      pick.append(icon(r.local ? "laptop" : "folder"), text);
      pick.title = r.local ? "Tasks without a repository" : r.address;
      if (r.id === current) pick.setAttribute("aria-current", "true");
      pick.onclick = () => { current = r.id; milestone = 0; tell(""); draw(); load(); };
      li.append(pick);
      if (r.local) return li; // it is always there
      const remove = iconButton("trash", `Remove ${r.name} and its tasks from this list`);
      sure(remove, "Remove?", async () => {
        remove.classList.remove("sure");
        try {
          await board("Remove", r.id);
          list = list.filter((o) => o !== r);
          git.delete(r.id);
          if (current === r.id) current = list[0]?.id ?? null;
        } catch (error) {
          tell(reason(error), true);
        }
        draw();
      });
      li.append(remove);
      return li;
    }));
    const known = new Set(repos().map((r) => place(r).toLowerCase()));
    const others = [...new Set(checkouts.map((c) => c.address))].filter((a) => !known.has(a) && a.includes("/"));
    $("found").hidden = !others.length;
    $("found").querySelector("ul").replaceChildren(...others.map((a) => {
      const li = element("li", "entry");
      const pick = element("button", "pick");
      const text = element("span", "text");
      text.append(element("span", "", a.split("/").pop()), element("small", "", a));
      pick.append(icon("plus"), text);
      pick.title = `Add ${a}`;
      pick.onclick = () => add("https://" + a);
      li.append(pick);
      return li;
    }));
  }

  async function add(address) {
    const r = await board("Add", address);
    current = r.id;
    milestone = 0;
    put(r);
    load(r.id);
    return r;
  }

  function drawBoard(r, g) {
    const count = (m) => {
      const all = r.tasks.filter((t) => t.milestone === m.id);
      return `${all.filter((t) => t.state === "done").length} of ${all.length}`;
    };
    if (!r.milestones.some((m) => m.id === milestone)) milestone = 0;
    const chip = (id, name, more, title) => {
      const b = element("button", "chip");
      b.append(element("b", "", name));
      if (more) b.append(element("span", "", more));
      if (title) b.title = title;
      b.setAttribute("aria-pressed", milestone === id);
      b.onclick = () => { milestone = id; draw(); };
      return b;
    };
    const chips = [chip(0, "All tasks", "")];
    for (const m of r.milestones) {
      const late = m.due && m.due < new Date().toLocaleDateString("sv") && r.tasks.some((t) => t.milestone === m.id && t.state !== "done");
      const c = chip(m.id, m.name, `${count(m)} done${m.due ? ` · ${late ? "was due" : "due"} ${day(m.due)}` : ""}`);
      c.classList.toggle("late", Boolean(late));
      chips.push(c);
    }
    const plus = iconButton("plus", "New milestone");
    plus.onclick = () => milestoneDialog(r, { id: 0, name: "", due: "" });
    const edit = iconButton("settings", "Change this milestone");
    edit.hidden = !milestone;
    edit.onclick = () => milestoneDialog(r, r.milestones.find((m) => m.id === milestone));
    $("milestones").replaceChildren(...chips, edit, plus);

    const shown = r.tasks.filter((t) => !milestone || t.milestone === milestone);
    $("columns").replaceChildren(...Object.entries(states).map(([state, title]) => {
      const column = element("section", "lane");
      const tasks = shown.filter((t) => t.state === state);
      const head = element("div", "head");
      head.append(element("h3", "", title), element("span", "tally", String(tasks.length)));
      const plus = iconButton("plus", `New task in ${title}`);
      plus.onclick = () => taskDialog(r, { id: 0, title: "", notes: "", state, milestone });
      head.append(plus);
      const ul = element("ul");
      ul.append(...tasks.map((t) => card(r, g, t)));
      if (!tasks.length) ul.append(element("li", "none", "Drop a task here"));
      column.append(head, ul);
      column.ondragover = (event) => {
        if (!dragged) return;
        event.preventDefault();
        column.classList.add("over");
      };
      column.ondragleave = (event) => { if (!column.contains(event.relatedTarget)) column.classList.remove("over"); };
      column.ondrop = (event) => {
        event.preventDefault();
        const id = dragged;
        drop();
        const below = [...ul.querySelectorAll(".card")].find((c) => { const b = c.getBoundingClientRect(); return event.clientY < b.top + b.height / 2; });
        act("MoveTask", r.id, id, state, Number(below?.dataset.task ?? 0));
      };
      return column;
    }));
  }

  let dragged = 0;
  function drop() {
    dragged = 0;
    for (const e of document.querySelectorAll("#columns .dragging, #columns .over")) e.classList.remove("dragging", "over");
  }

  function card(r, g, t) {
    const li = element("li", "card");
    li.dataset.task = t.id;
    li.draggable = true;
    li.ondragstart = (event) => {
      dragged = t.id;
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("text/plain", t.title);
      setTimeout(() => li.classList.add("dragging"));
    };
    li.ondragend = () => { drop(); draw(); };
    const open = element("button", "pick");
    open.append(element("span", "title", t.title));
    const more = element("span", "more");
    if (t.issue) more.append(element("span", "", `#${t.issue}`));
    const m = r.milestones.find((x) => x.id === t.milestone);
    if (m && !milestone) more.append(element("span", "", m.name));
    if (t.branch) {
      const b = element("span", "branch");
      b.append(icon("branch"), element("span", "", t.branch));
      more.append(b);
    }
    const q = t.branch && g?.requests?.find((q) => q.branch === t.branch && !q.fork);
    if (q) more.append(element("span", "on", `Request ${q.number}`));
    if (pending(r, t)) more.append(element("span", "busy", "Not sent yet"));
    if (more.children.length) open.append(more);
    open.onclick = () => taskDialog(r, t);
    li.append(open);
    return li;
  }

  function drawGit(r, g, at) {
    const row = (title, detail, ...buttons) => {
      const li = element("li");
      const text = element("div", "text");
      text.append(element("span", "", title));
      if (detail) text.append(element("small", "", detail));
      li.append(text, ...buttons);
      return li;
    };
    const button = (text, action, label) => {
      const b = element("button", "", text);
      if (label) b.setAttribute("aria-label", label);
      b.onclick = action;
      return b;
    };
    const fill = (id, rows, note) => {
      $(id).querySelector("ul").replaceChildren(...rows);
      $(id).querySelector(".note").textContent = rows.length ? "" : note;
    };
    fill("checkouts", at.map((c) => {
      const does = !c.published ? "Publish branch" : c.ahead && c.behind ? "" : c.behind ? `Pull ${c.behind}` : c.ahead ? `Push ${c.ahead}` : "Fetch";
      const facts = [nameOf(c.workspace) ?? c.workspace, c.files ? several(c.files, "changed file") : "no changes"];
      if (!c.published) facts.push("only in this workspace");
      if (c.ahead) facts.push(`${several(c.ahead, "commit")} to push`);
      if (c.behind) facts.push(`${several(c.behind, "commit")} to pull`);
      if (c.ahead && c.behind) facts.push("run git pull --rebase in its shell");
      const buttons = [];
      if (does) {
        const b = button(does, async () => {
          b.disabled = true;
          tell(`${does}…`);
          try {
            await project("SyncBranch", c.workspace, c.project);
            tell("");
          } catch (error) {
            tell(reason(error), true);
          }
          checkouts = await board("Checkouts").catch(() => checkouts);
          draw();
        }, `${does}: ${c.branch}`);
        buttons.push(b);
      }
      const w = workspaces.find((w) => w.id === c.workspace);
      if (w) buttons.push(button("Open", () => app.go(w, c.project), `Open ${c.branch} in ${w.name}`));
      return row(c.branch, facts.join(" · "), ...buttons);
    }), "Not open in a running workspace.");
    const start = (branch, base) => button("New workspace", () => create({ repo: r.id, branch, base }), `New workspace for ${branch}`);
    const requests = g?.requests ?? [];
    fill("requests", requests.slice(0, 50).map((q) => row(`#${q.number} ${q.title}`,
      `${q.draft ? "Draft by" : "By"} ${q.author} · ${q.fork ? "from a fork" : q.branch}`,
      ...(q.url ? [button("Show", () => app.browse(q.url), `Show request ${q.number}`)] : []),
      start(q.fork ? `pr-${q.number}` : q.branch, q.fork ? q.ref : ""))), g?.requestsNote || "No open requests.");
    const find = $("branch-filter").value.trim().toLowerCase();
    const branches = (g?.refs?.branches ?? []).filter((b) => b.toLowerCase().includes(find));
    fill("branches", branches.slice(0, 50).map((b) => row(b, b === g.refs.default ? "Default branch" : "", start(b, ""))),
      g?.refsNote || "No such branch.");
    if (branches.length > 50) $("branches").querySelector(".note").textContent = `${branches.length - 50} more. Type to find one.`;
  }

  // --- dialogs ---

  function dialog(id) {
    const d = $(id);
    d.querySelector(".error").textContent = "";
    app.cover();
    d.showModal();
    return d;
  }

  function options(select, entries, value) {
    select.replaceChildren(...entries.map(([v, text]) => new Option(text, v)));
    select.value = value;
  }

  function taskDialog(r, t) {
    const d = dialog("task-dialog");
    const f = d.querySelector("form").elements;
    const fail = (error) => { d.querySelector(".error").textContent = reason(error); };
    d.querySelector("h2").textContent = t.id ? "Task" : "New task";
    f.title.value = t.title;
    f.notes.value = t.notes ?? "";
    options(f.state, Object.entries(states), t.state);
    options(f.milestone, [[0, "None"], ...r.milestones.map((m) => [m.id, m.name])], t.milestone ?? 0);
    const read = () => ({ ...t, title: f.title.value, notes: f.notes.value, state: f.state.value, milestone: Number(f.milestone.value) });
    const save = async () => { put(await board("SaveTask", r.id, read())); return t.id || repo(r.id).tasks[0].id; };
    const w = workspaces.find((w) => w.id === t.workspace);
    const link = d.querySelector(".linked");
    link.hidden = !t.id;
    link.querySelector(".note").textContent = t.issue ? `Linked to issue ${t.issue}. Title, milestone and Done are synced. Notes stay here.`
      : r.forge ? `Only on this Mac. An issue on ${r.forge} shows the title and the notes to everybody who can see the project.` : "Only on this Mac.";
    const publish = link.querySelector(".publish");
    publish.hidden = Boolean(t.issue) || !r.forge;
    publish.textContent = `Create issue on ${r.forge}`;
    publish.onclick = async () => {
      publish.disabled = true;
      try { await save(); put(await board("Publish", r.id, t.id)); d.close(); } catch (error) { fail(error); }
      publish.disabled = false;
    };
    const visit = link.querySelector(".visit");
    visit.hidden = !t.url;
    visit.onclick = () => { d.close(); app.browse(t.url); };
    const work = d.querySelector(".work");
    work.textContent = w ? `Open in ${w.name}` : "Start work";
    work.hidden = t.state === "done" && !w;
    work.onclick = async () => {
      try {
        const id = await save();
        d.close();
        if (w) return app.go(w, checkouts.find((c) => c.workspace === w.id && c.branch === t.branch)?.project);
        create({ repo: r.id, tasksOf: r.id, task: id, branch: await board("BranchFor", r.id, id) });
      } catch (error) { fail(error); }
    };
    const remove = d.querySelector(".delete");
    remove.hidden = !t.id;
    remove.replaceChildren("Delete");
    remove.classList.remove("sure");
    sure(remove, t.issue ? "Delete here, keep the issue?" : "Delete?", async () => {
      try { put(await board("DeleteTask", r.id, t.id)); d.close(); } catch (error) { fail(error); }
    });
    d.querySelector("form").onsubmit = async (event) => {
      event.preventDefault();
      try { await save(); d.close(); } catch (error) { fail(error); }
    };
    f.title.focus();
  }

  function milestoneDialog(r, m) {
    const d = dialog("milestone-dialog");
    const f = d.querySelector("form").elements;
    const fail = (error) => { d.querySelector(".error").textContent = reason(error); };
    d.querySelector("h2").textContent = m.id ? "Milestone" : "New milestone";
    f.title.value = m.name;
    f.due.value = m.due ?? "";
    const remove = d.querySelector(".delete");
    remove.hidden = !m.id;
    remove.replaceChildren("Delete");
    remove.classList.remove("sure");
    sure(remove, "Delete? Its tasks stay.", async () => {
      try { put(await board("DeleteMilestone", r.id, m.id)); d.close(); } catch (error) { fail(error); }
    });
    d.querySelector("form").onsubmit = async (event) => {
      event.preventDefault();
      try { put(await board("SaveMilestone", r.id, { id: m.id, name: f.title.value, due: f.due.value })); d.close(); } catch (error) { fail(error); }
    };
    f.title.focus();
  }

  // create opens the dialog that makes a workspace from a project and a branch.
  // The task can be a local one, which goes with any project.
  async function create({ repo: id = current, branch = "", base = "", task = 0, tasksOf = "" } = {}) {
    if (!list.length) list = await board("List").catch(() => []);
    const d = dialog("create-dialog");
    const form = d.querySelector("form");
    const f = form.elements;
    const error = d.querySelector(".error");
    const matches = $("branch-matches");
    let named = false; // the user has chosen the name of the workspace
    let from = base; // the ref of a request, instead of a branch
    let failedIn = ""; // a workspace that was made before something went wrong
    const r = () => repo(f.project.value);
    const g = () => git.get(f.project.value);
    const known = () => g()?.refs?.branches.includes(f.branch.value.trim());

    const fillProjects = (value) => {
      options(f.project, repos().map((x) => [x.id, x.name]), value ?? repos()[0]?.id ?? "");
      d.querySelector(".add").hidden = repos().length > 0;
    };
    const update = () => {
      const b = f.branch.value.trim();
      const start = g()?.refs?.default ?? "";
      const branches = g()?.refs?.branches ?? [];
      const old = f.base.value;
      if (f.base.dataset.of !== f.project.value + branches.length) {
        f.base.dataset.of = f.project.value + branches.length;
        options(f.base, branches.map((x) => [x, x]), branches.includes(old) ? old : start);
      }
      const isNew = b && branches.length && !known() && !from;
      d.querySelector(".from").hidden = !isNew;
      d.querySelector(".branch-note").textContent = from ? "Gets the commits of this request in a new branch."
        : !b ? `Leave it empty for ${start || "the default branch"}.`
        : known() ? "Opens the existing branch." : branches.length ? "Makes a new branch. It stays in the workspace until you publish it." : g()?.refsNote ?? "";
      const fresh = f.where.value.startsWith("+");
      for (const e of d.querySelectorAll(".fresh")) e.hidden = !fresh;
      if (!named) f.title.value = r() ? [r().name, b || start].filter(Boolean).join(" ").slice(0, 60) : "";
      form.querySelector("[type=submit]").disabled = !r();
    };
    const suggest = () => {
      const text = f.branch.value.trim().toLowerCase().replace(/^#/, "");
      const found = [
        ...(r()?.tasks ?? []).filter((t) => t.state !== "done" && t.title.toLowerCase().includes(text) || text && String(t.issue ?? "") === text)
          .map((t) => ({ icon: "check", text: t.title, more: t.issue ? `Issue ${t.issue}` : "Task", pick: async () => { task = t.id; tasksOf = r().id; from = ""; f.branch.value = await board("BranchFor", r().id, t.id); } })),
        ...(g()?.requests ?? []).filter((q) => q.title.toLowerCase().includes(text) || q.branch.toLowerCase().includes(text) || String(q.number) === text)
          .map((q) => ({ icon: "review", text: q.title, more: `Request ${q.number}`, pick: () => { from = q.fork ? q.ref : ""; f.branch.value = q.fork ? `pr-${q.number}` : q.branch; } })),
        ...(g()?.refs?.branches ?? []).filter((b) => b.toLowerCase().includes(text))
          .map((b) => ({ icon: "branch", text: b, more: "Branch", pick: () => { from = ""; f.branch.value = b; } })),
      ];
      // A few of each kind, so that many branches do not hide the tasks.
      const few = found.filter((x, i) => found.slice(0, i).filter((y) => y.icon === x.icon).length < (text ? 5 : 3));
      matches.replaceChildren(...few.map((x) => {
        const li = element("li");
        const b = element("button", "pick");
        b.type = "button";
        b.append(icon(x.icon), element("span", "text", x.text), element("small", "", x.more));
        b.onclick = async () => { await x.pick(); matches.hidden = true; update(); f.branch.focus(); matches.hidden = true; };
        li.append(b);
        return li;
      }));
      matches.hidden = !few.length;
    };

    fillProjects(repos().some((x) => x.id === id) ? id : undefined);
    options(f.where, [["+", "A new workspace"], ...servers().map((h) => [`+${h}`, `A new workspace on ${h}`]),
      ...workspaces.filter((w) => w.status.state !== "away").map((w) => [w.id, w.host ? `${w.name} on ${w.host}` : w.name])], "+");
    f.base.dataset.of = "";
    f.branch.value = branch;
    f.command.value = "";
    f.keys.checked = false;
    f.network.value = "open";
    matches.hidden = true;
    update();
    load(f.project.value).then(update);

    f.project.onchange = () => { from = ""; if (!repo(tasksOf)?.local) task = 0; update(); load(f.project.value).then(update); };
    f.where.onchange = update;
    f.title.oninput = () => { named = f.title.value !== ""; };
    f.branch.oninput = () => { from = ""; update(); suggest(); };
    f.branch.onfocus = suggest;
    f.branch.onkeydown = (event) => {
      if (event.key === "ArrowDown" && !matches.hidden) { event.preventDefault(); matches.querySelector("button")?.focus(); }
      if (event.key === "Escape" && !matches.hidden) { event.preventDefault(); matches.hidden = true; }
    };
    matches.onkeydown = (event) => {
      const all = [...matches.querySelectorAll("button")];
      const i = all.indexOf(document.activeElement);
      if (event.key === "ArrowDown") { event.preventDefault(); all[Math.min(i + 1, all.length - 1)].focus(); }
      if (event.key === "ArrowUp") { event.preventDefault(); (all[i - 1] ?? f.branch).focus(); }
      if (event.key === "Escape") { event.preventDefault(); f.branch.focus(); matches.hidden = true; }
    };
    form.onfocusin = (event) => { if (!event.target.closest(".branch")) matches.hidden = true; };
    d.querySelector(".add-project").onclick = () => { d.querySelector(".add").hidden = false; f.address.focus(); };
    const addProject = async () => {
      error.textContent = "";
      try {
        const added = await add(f.address.value);
        f.address.value = "";
        fillProjects(added.id);
        update();
        load(added.id).then(update);
        f.branch.focus();
      } catch (e) { error.textContent = reason(e); }
    };
    d.querySelector(".add button").onclick = addProject;
    f.address.onkeydown = (event) => { if (event.key === "Enter") { event.preventDefault(); addProject(); } };
    form.onkeydown = (event) => { if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) { event.preventDefault(); form.requestSubmit(); } };

    form.onsubmit = async (event) => {
      event.preventDefault();
      const chosen = r();
      const b = f.branch.value.trim();
      const start = from || (b && !known() ? f.base.value : "");
      const progress = d.querySelector(".progress");
      const step = d.querySelector(".step");
      for (const e of form.querySelectorAll("fieldset")) e.disabled = true;
      progress.hidden = false;
      error.textContent = "";
      try {
        let w = workspaces.find((x) => x.id === (failedIn || f.where.value));
        if (!w) {
          step.textContent = "Making the workspace…";
          const info = await app.create(f.where.value.slice(1), f.title.value);
          w = app.added({ ...info, settings: { ...info.settings, network: f.network.value } });
          failedIn = w.id;
        }
        if (w.status.state !== "running") {
          step.textContent = "Starting Linux…";
          await app.start(w);
          if (w.status.state !== "running") throw new Error(w.status.error || "Linux did not start");
        }
        if (f.keys.checked && f.where.value.startsWith("+")) {
          step.textContent = "Looking for your keys. 1Password may ask you to unlock it.";
          const got = await call("SetIdentity", w.id, true);
          w.identity = got.on;
          if (got.error) throw new Error(got.error);
        }
        step.textContent = `Getting ${chosen.name}…`;
        const p = await project("Open", w.id, chosen.address, b, start);
        const t = repo(tasksOf)?.tasks.find((t) => t.id === task);
        if (t) put(await board("SaveTask", tasksOf, { ...t, branch: p.branch, workspace: w.id, state: t.state === "todo" ? "doing" : t.state }));
        if (f.more.checked) {
          failedIn = "";
          task = 0;
          from = "";
          named = false;
          f.branch.value = "";
          app.opened(w, p, f.command.value.trim(), false);
          step.textContent = `${w.name} is ready.`;
        } else {
          d.close();
          app.opened(w, p, f.command.value.trim(), true);
        }
      } catch (e) {
        step.textContent = "";
        error.textContent = reason(e);
        if (reason(e).includes("sign-in")) d.querySelector("details").open = true;
      }
      for (const e of form.querySelectorAll("fieldset")) e.disabled = false;
      progress.hidden = true;
      update();
    };
    f.branch.focus();
    matches.hidden = true;
  }

  // --- wiring ---

  for (const d of document.querySelectorAll("dialog")) {
    for (const b of d.querySelectorAll(".close")) b.onclick = () => d.close();
    d.addEventListener("cancel", (event) => { if (d.querySelector("fieldset:disabled")) event.preventDefault(); });
    d.addEventListener("close", () => { app.uncover(); draw(); });
  }
  for (const b of $("project-tabs").children) b.onclick = () => { tab = b.dataset.tab; draw(); };
  $("project-sync").onclick = sync;
  $("project-create").onclick = () => create();
  $("branch-filter").oninput = draw;
  $("add-project").onclick = () => {
    $("project-form").hidden = !$("project-form").hidden;
    $("add-project").setAttribute("aria-expanded", !$("project-form").hidden);
    if (!$("project-form").hidden) $("project-form").elements.address.focus();
  };
  $("project-form").onsubmit = async (event) => {
    event.preventDefault();
    const note = $("project-form").querySelector(".note");
    try {
      await add($("project-form").elements.address.value);
      $("project-form").elements.address.value = "";
      note.textContent = "";
      $("add-project").click();
    } catch (error) {
      note.textContent = reason(error);
    }
  };
  return { show, create };
}
