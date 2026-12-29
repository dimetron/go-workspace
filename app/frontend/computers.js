// The Remote servers screen: the other Macs whose workspaces are shown here,
// and the links that let other Macs use the workspaces of this one.
import { openMenu } from "./menu.js";
import { links, remotes } from "./services.js";

const day = (iso) => new Date(iso).toLocaleDateString(undefined, { month: "short", day: "numeric" });
const time = (iso) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export function computers({ element, icon, iconButton, sure, sentence, reason, isShown, servers, count, open }) {
  const $ = (id) => document.getElementById(id);
  const several = (n, one) => `${n} ${one}${n === 1 ? "" : "s"}`;
  const share = $("share-dialog");
  const add = $("server-dialog");
  let sharing = { computer: "", links: [], addresses: [] };

  async function refresh() {
    try {
      sharing = await links("Sharing");
    } catch (error) {
      sharing = { ...sharing, problem: reason(error) };
    }
    draw();
    drawShare();
  }

  // --- the screen ---

  const states = { connected: "Connected", connecting: "Connecting…", failed: "Not connected" };

  function draw() {
    if (!isShown()) return;
    const n = sharing.links.length;
    const note = $("this-computer").querySelector("small");
    $("this-computer").querySelector(".name").textContent = sharing.computer;
    note.textContent = sharing.problem ? sentence(sharing.problem) : n ? `Shared · ${several(n, "link")}` : "Not shared";
    note.classList.toggle("bad", Boolean(sharing.problem));
    $("manage-links").textContent = n ? "Manage" : "Share…";

    const list = servers();
    $("server-note").textContent = list.length ? "" : "No servers yet. On the other Mac, open this screen, choose Share and create a link. Then add it here.";
    $("server-list").replaceChildren(...list.map((h) => {
      const li = element("li", "box computer");
      const badge = element("span", "badge");
      badge.append(icon("laptop"), element("i", `dot ${{ connected: "running", connecting: "starting" }[h.state] ?? "failed"}`));
      const text = element("span", "text");
      const title = element("span");
      title.append(element("b", "name", h.name));
      if (h.computer && h.computer !== h.name) title.append(element("span", "tag", h.computer));
      const facts = h.state === "failed" ? h.error || states.failed
        : [states[h.state], h.state === "connected" && several(count(h.name), "workspace")].filter(Boolean).join(" · ");
      const small = element("small", h.state === "failed" ? "bad" : "", facts);
      text.append(title, small, element("small", "address", h.address));
      const show = element("button", "", h.state === "failed" ? "Connect again" : "Open");
      show.disabled = h.state === "connecting" || h.state === "connected" && !count(h.name);
      show.setAttribute("aria-label", `${show.textContent}: ${h.name}`);
      show.onclick = () => (h.state === "failed" ? act("Retry", h.name) : open(h.name));
      const more = iconButton("more", `More for ${h.name}`);
      more.onclick = () => {
        const r = more.getBoundingClientRect();
        const at = { x: r.right - 200, y: r.bottom + 4 };
        // Removing it throws its key away, and only a new link brings it back.
        const ask = () => openMenu([
          ["Keep It", "close", () => {}],
          [`Remove ${h.name}`, "trash", () => act("Remove", h.name)],
        ], at, { element, icon });
        openMenu([
          ["Copy Address", "copy", () => navigator.clipboard.writeText(h.address)],
          ["Connect Again", "reload", () => act("Retry", h.name)],
          ["Remove Server…", "trash", ask],
        ], at, { element, icon });
      };
      li.append(badge, text, show, more);
      return li;
    }));
  }

  async function act(method, name) {
    try {
      await remotes(method, name);
      $("server-note").classList.remove("bad");
      draw();
    } catch (error) {
      $("server-note").textContent = reason(error);
      $("server-note").classList.add("bad");
    }
  }

  // --- share this computer ---

  const form = share.querySelector("form");
  const get = (selector) => share.querySelector(selector);
  const fail = (error) => { get(".error").textContent = error ? reason(error) : ""; };
  const who = () => form.elements.who.value;

  function drawShare() {
    if (!share.open) return;
    const n = sharing.links.length;
    get(".tally").textContent = n ? several(n, "active link") : "Not shared";
    get(".tally").classList.toggle("on", n > 0);
    get(".who-note").textContent = { other: "Over Tailscale, the local network or another address that it can reach", this: "Another user or program of this Mac. Nothing outside can connect", custom: "A name or address that leads here, such as one of a router that forwards to this Mac" }[who()];
    get(".address").hidden = who() !== "other";
    get(".custom").hidden = who() !== "custom";
    const { address } = form.elements;
    const old = address.value;
    address.replaceChildren(...sharing.addresses.map((a) => new Option(`${a.label} · ${a.address}`, a.address)));
    if (sharing.addresses.some((a) => a.address === old)) address.value = old;
    get(".create").disabled = who() === "other" && !sharing.addresses.length;
    get(".shown-as b").textContent = sharing.computer;
    get(".active").hidden = !n;
    if (get(".active .sure")) return; // somebody is about to answer
    get(".active ul").replaceChildren(...sharing.links.map((l) => {
      const li = element("li");
      const text = element("span", "text");
      const used = l.active ? "In use now" : l.used ? `Last used ${time(l.used)}` : "Not used yet";
      text.append(element("span", "", `Link · ${day(l.created)}`), element("small", "", `${l.address} · ${used}`));
      text.title = `Created ${time(l.created)}`;
      const shell = element("label", "shell");
      const box = element("input", "switch");
      box.type = "checkbox";
      box.checked = l.shell;
      box.onchange = async () => {
        try { await links("AllowShell", l.id, box.checked); fail(); } catch (error) { fail(error); }
        refresh();
      };
      shell.title = "Also gives shells of this Mac itself, outside the sandboxes, which can reach all your files. Switching it off ends them.";
      shell.append(element("span", "", "Terminal"), box);
      const end = element("button", "", "Revoke");
      end.type = "button";
      end.setAttribute("aria-label", `Revoke the link of ${time(l.created)}`);
      sure(end, "Revoke?", async () => {
        end.classList.remove("sure");
        try { await links("Revoke", l.id); fail(); get(".made").hidden = true; } catch (error) { fail(error); }
        refresh();
      });
      li.classList.toggle("on", l.active);
      li.append(text, shell, end);
      return li;
    }));
  }

  $("manage-links").onclick = () => {
    get(".made").hidden = true;
    get(".made code").textContent = "";
    get(".rename").hidden = true;
    get(".shown-as").hidden = false;
    fail();
    share.showModal();
    get(".create").focus({ preventScroll: true });
    drawShare();
    refresh();
  };
  // The link is a secret, so it does not stay in the window.
  share.addEventListener("close", () => { get(".made code").textContent = ""; });
  for (const radio of form.elements.who) radio.onchange = drawShare;
  get(".again").onclick = refresh;
  form.onsubmit = async (event) => {
    event.preventDefault();
    if (!get(".rename").hidden && document.activeElement === form.elements.computer) return rename();
    fail();
    get(".create").disabled = true;
    try {
      const address = { other: form.elements.address.value, this: "127.0.0.1", custom: form.elements.custom.value.trim() }[who()];
      get(".made code").textContent = await links("Create", address);
      get(".made").hidden = false;
    } catch (error) {
      fail(error);
    }
    get(".create").disabled = false;
    refresh();
  };
  const copy = get(".copy");
  copy.onclick = async () => {
    await navigator.clipboard.writeText(get(".made code").textContent);
    copy.replaceChildren(icon("check"));
    setTimeout(() => copy.replaceChildren(icon("copy")), 1500);
  };
  get(".shown-as button").onclick = () => {
    get(".shown-as").hidden = true;
    get(".rename").hidden = false;
    form.elements.computer.value = sharing.computer;
    form.elements.computer.select();
  };
  async function rename() {
    try {
      await links("Rename", form.elements.computer.value.trim());
      fail();
      get(".rename").hidden = true;
      get(".shown-as").hidden = false;
    } catch (error) {
      fail(error);
    }
    refresh();
  }
  get(".rename button").onclick = rename;

  // --- add a server ---

  const fields = add.querySelector("form").elements;
  const problem = add.querySelector(".error");
  $("add-server").onclick = () => {
    fields.link.value = fields.title.value = problem.textContent = "";
    add.showModal();
    fields.link.focus();
  };
  add.addEventListener("close", () => { fields.link.value = ""; });
  fields.link.onkeydown = (event) => { if (event.key === "Enter") { event.preventDefault(); add.querySelector("form").requestSubmit(); } };
  add.querySelector("form").onsubmit = async (event) => {
    event.preventDefault();
    problem.textContent = "";
    try {
      await remotes("Add", fields.link.value, fields.title.value.trim());
      add.close();
    } catch (error) {
      problem.textContent = reason(error);
    }
  };

  return { show: () => { draw(); refresh(); }, draw, links: refresh };
}
