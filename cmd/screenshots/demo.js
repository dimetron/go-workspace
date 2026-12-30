// Stands in for the app behind the page, with made-up data for the pictures.
const q = new URLSearchParams(location.search);
const GB = 1e9, MB = 1e6;
const handlers = {};
const emit = (name, data) => (handlers[name] ?? []).forEach((f) => f({ data }));
const ago = (seconds) => new Date(Date.now() - seconds * 1000).toISOString();

const net = (rules = []) => ({
  plan: { rest: "mac", mac: "192.168.1.0/24", phone: "203.0.113.0/24" }, iphone: { on: true, interface: "" },
  policy: { deny: false, cluster: true, rules }, names: [{ name: "db.example.com", address: "192.168.1.20" }], dns: [],
});
const port = (name, number) => ({ kind: "service", namespace: "default", name, port: number, label: "http", scheme: "http" });
const workspace = (id, name, rules) => ({ id, name, settings: { network: "open" }, net: net(rules), autoStart: { docker: true, k3s: true }, access: { docker: true, k3s: true, tailscale: false } });
const shop = workspace("shop", "shop", [{ app: "", host: "telemetry.example.com", allow: false }, { app: "/usr/bin/node", host: "registry.npmjs.org", allow: true }]);
const docs = workspace("docs-site", "docs-site"), trial = workspace("trial", "agent-trial");
const remote = workspace("main", "main");

const host = (name, ports, sent, received, allow = true, rule = false) => ({ host: name, address: "", ports, allowed: allow ? 4 : 0, denied: allow ? 0 : 7, sent, received, last: ago(40), allow, rule });
const program = (app, hosts) => ({ app, hosts, allow: true, rule: false, last: ago(40), denied: hosts.reduce((n, h) => n + h.denied, 0), allowed: 4, sent: hosts.reduce((n, h) => n + h.sent, 0), received: hosts.reduce((n, h) => n + h.received, 0) });
const container = (name, image, ports) => ({ name, image, ports, status: "Up 2 hours", running: true });
const pod = (namespace, name, status = "Running", ok = true) => ({ namespace, name, status, ok });
const task = (id, title, state, more = {}) => ({ id, title, state, ...more });
const block = (name, kind, size, parts, more = {}) => ({ name, kind, size, parts, ...more });
const link = (ifname, local, prefixlen, mtu, down, up) => ({ ifname, link_type: "ether", address: "02:00:00:00:00:01", mtu, operstate: "UP", addr_info: [{ family: "inet", local, prefixlen }], stats64: { rx: { bytes: down }, tx: { bytes: up } } });

const disk = [
  block("shop", "workspace", 14.2 * GB, [
    block("Docker", "docker", 7.6 * GB, [block("Images", "docker", 4.9 * GB), block("Build cache", "docker", 1.9 * GB), block("Volumes", "docker", .8 * GB)]),
    block("k3s", "k3s", 2.1 * GB), block("Home folder", "home", 1.6 * GB), block("Projects", "projects", 1.3 * GB, [block("shop", "projects", .8 * GB), block("payments", "projects", .5 * GB)]),
    block("Registry", "registry", .6 * GB), block("Snapshots", "snapshots", 1 * GB),
  ], { workspace: "shop" }),
  block("docs-site", "workspace", 3.4 * GB, [block("Docker", "docker", 1.8 * GB), block("Home folder", "home", .9 * GB), block("Projects", "projects", .7 * GB)], { workspace: "docs-site" }),
  block("agent-trial", "workspace", 1.7 * GB, [block("Projects", "projects", .9 * GB), block("Home folder", "home", .8 * GB)], { workspace: "trial" }),
  block("Linux system", "system", 1.2 * GB),
];

const answers = {
  "Workspaces.List": [shop, docs, trial],
  "Workspaces.Now": { states: [], first: false },
  "Workspaces.Status": { state: "running" },
  "Workspaces.MacInterfaces": [{ name: "en10", label: "iPhone USB", address: "172.20.10.2", subnet: "172.20.10.0/28", phone: true }, { name: "en0", label: "Wi-Fi", address: "192.168.1.5", subnet: "192.168.1.0/24", phone: false }],
  "Workspaces.VPN": { known: true, tunnels: [{ name: "utun4", address: "10.8.0.6" }] },
  "Workspaces.PhoneState": { on: true, interface: "en10", found: true, address: "172.20.10.2" },
  "Workspaces.Interfaces": { links: [link("eth0", "10.0.2.15", 24, 1500, 812 * MB, 64 * MB), link("phone0", "10.0.3.15", 24, 1400, 12 * MB, 2 * MB)], routes: [{ dst: "default", gateway: "10.0.2.2", dev: "eth0" }], dns: ["10.0.2.3"] },
  "Workspaces.Traffic": { programs: [
    program("/usr/bin/git", [host("github.com", ["tcp 443"], 2 * MB, 48 * MB)]),
    program("/usr/bin/node", [host("registry.npmjs.org", ["tcp 443"], 1 * MB, 212 * MB, true, true), host("telemetry.example.com", ["tcp 443"], 0, 0, false, true)]),
    program("/usr/local/go/bin/go", [host("proxy.golang.org", ["tcp 443"], 1 * MB, 96 * MB), host("sum.golang.org", ["tcp 443"], .2 * MB, 3 * MB)]),
    program("/usr/sbin/tailscaled", [host("controlplane.tailscale.com", ["tcp 443"], .1 * MB, .4 * MB), host("derp1.tailscale.com", ["tcp 443"], .1 * MB, .1 * MB)]),
    program("", [host("203.0.113.20", ["udp 3478"], .1 * MB, .1 * MB), host("198.51.100.7", ["udp 3478"], .1 * MB, .1 * MB), host("192.168.1.40", ["udp 41641"], 1 * MB, 3 * MB), host("10.20.0.7", ["udp 41641"], .3 * MB, .5 * MB), host("10.43.0.10", ["udp 53"], .1 * MB, .1 * MB)]),
  ] },
  "Workspaces.TrafficHistory": [[3300, "git", "github.com", 3], [2900, "node", "registry.npmjs.org", 14], [2880, "node", "telemetry.example.com", -2], [2820, "node", "registry.npmjs.org", 9], [2100, "go", "proxy.golang.org", 11], [2090, "go", "sum.golang.org", 4],
    [1500, "node", "telemetry.example.com", -3], [1440, "node", "registry.npmjs.org", 6], [900, "git", "github.com", 2], [840, "git", "github.com", 0], [420, "go", "proxy.golang.org", 5], [300, "node", "telemetry.example.com", -2], [130, "node", "registry.npmjs.org", 8], [40, "git", "github.com", 1], [35, "", "192.168.1.40", 1, "udp 41641"], [30, "", "203.0.113.20", 1, "udp 3478"], [20, "", "10.20.0.7", 1, "udp 41641"],
  ].map(([at, app, host, n, port = "tcp 443"]) => ({ app: app === "go" ? "/usr/local/go/bin/go" : app && `/usr/bin/${app}`, host, address: "", port, allowed: Math.max(n, 0), denied: Math.max(-n, 0), sent: n < 0 ? 0 : (n + 1) * 20000, received: n < 0 ? 0 : (n + 1) * 3 * MB, last: ago(at) })),
  "Workspaces.ProgramDetails": { app: "/usr/bin/node", comparing: false, files: [
    { sha256: "3b1f0c5e7a9d2846b0c7e1f3a5d8926470be1c3d5f7a9b8c6d4e2f10a3b5c7d9", size: 61 * MB, modified: ago(5400), first: ago(1500), last: ago(130), container: false, origin: "changed" },
    { sha256: "c07a4e92d1b86f35e0a9c4d7b2f81635ca9e07d4b3f1628a5c0e9d7b4f2a6183", size: 58 * MB, modified: "1970-01-01T00:00:00Z", first: ago(2900), last: ago(2820), container: false, origin: "image" },
  ], processes: [[412, 130, 1000, "node /usr/bin/npm install", "registry.npmjs.org"], [398, 300, 1000, "node server.js --token [hidden]", "telemetry.example.com"], [371, 1440, 1000, "node /usr/bin/npm ci", "registry.npmjs.org"], [215, 2880, 0, "node /usr/bin/npm install -g pnpm", "registry.npmjs.org"]]
    .map(([pid, at, uid, command, host]) => ({ app: "/usr/bin/node", pid, started: ago(at + 3), uid, command, hosts: [host], last: ago(at), parents: [{ pid: 40, app: "/bin/bash" }, { pid: 12, app: "/usr/local/bin/pi" }], file: { sha256: "" } })) },
  "Workspaces.AddOns": {
    docker: { state: "running", version: "29.1.3", shared: true, containers: [container("shop-web", "shop:dev", "127.0.0.1:8080->80/tcp"), container("shop-db", "postgres:18", "127.0.0.1:5432->5432/tcp"), container("shop-cache", "valkey:9", "6379/tcp")] },
    k3s: { state: "running", version: "v1.36.1+k3s1", nodes: [{ name: "shop.sandbox", version: "v1.36.1+k3s1" }], pods: [pod("default", "shop-6d5f7c9b8-x2kq4"), pod("default", "payments-7c9d4f5b6-m8wzn"), pod("kube-system", "coredns-5688667fd4-7rjqd")] },
    registry: { state: "stopped", version: "3", address: "localhost:5000", images: [] }, tailscale: { state: "stopped" },
    access: { docker: true, k3s: true, tailscale: false }, dockerHost: "unix:///Users/you/Library/Caches/go-workspace/workspaces/shop/docker.sock", kubeconfig: "/Users/you/Library/Caches/go-workspace/workspaces/shop/kubeconfig.yaml", jobs: {},
  },
  "Workspaces.Ports": {
    ports: [port("shop", 8080), port("payments", 9090)],
    forwards: [{ ...port("shop", 8080), local: 8080, kept: true }, { ...port("payments", 9090), local: 9090, kept: true, problem: "port 9090 is in use on this Mac, choose another one" }, { ...port("payments", 9090), local: 52114, kept: false }],
  },
  "Workspaces.K3sVersions": { installed: "v1.36.1+k3s1", versions: [{ version: "v1.36.1+k3s1", channels: ["stable"] }] },
  "Workspaces.Snapshots": [], "Workspaces.Shares": [],
  "Workspaces.SnapshotSpace": { size: 1 * GB, count: 2, each: [{ workspace: "shop", size: 1 * GB, count: 2, held: {} }] },
  "Workspaces.Identity": { on: true, agent: "1Password", keys: ["GitHub"], user: "Sam Example <sam@example.com>" },
  "Workspaces.Resources": { cores: 12, total: 36 * GB, all: { cpu: 86, memory: 5.6 * GB }, app: { cpu: 4, memory: .3 * GB }, each: [{ workspace: "shop", cpu: 71, memory: 4.1 * GB }, { workspace: "docs-site", cpu: 11, memory: 1.2 * GB }], items: [] },
  "Workspaces.MemoryUse": [],
  "Workspaces.Disk": { total: 994 * GB, free: 412 * GB, all: block("go-workspace", "", disk.reduce((n, b) => n + b.size, 0), disk) },
  "Projects.List": [{ name: "shop", branch: "main", repo: "" }, { name: "shop--fix-checkout", branch: "fix/checkout-rounding", repo: "shop" }, { name: "payments", branch: "main", repo: "" }],
  "Projects.Changes": { repository: true, branch: "main", upstream: "origin/main", ahead: 0, behind: 0, files: [] },
  "Projects.Files": [],
  "Board.List": [
    { id: "local", name: "Local tasks", address: "", local: true, milestones: [], tasks: [], forge: "" },
    { id: "shop", name: "shop", address: "https://github.com/example/shop", forge: "GitHub", synced: ago(300), milestones: [{ id: 1, name: "Spring release", due: "2027-03-20" }], tasks: [
      task(1, "Import orders from CSV", "todo", { milestone: 1, issue: 41 }), task(2, "Dark mode for the invoice", "todo"),
      task(3, "Checkout rounds the total twice", "doing", { milestone: 1, issue: 38, branch: "fix/checkout-rounding", workspace: "shop" }),
      task(4, "Faster product search", "review", { milestone: 1, issue: 35, branch: "feature/search" }), task(5, "Move to PostgreSQL 18", "done", { issue: 29 }),
    ] },
    { id: "payments", name: "payments", address: "https://github.com/example/payments", forge: "GitHub", milestones: [], tasks: [] },
  ],
  "Board.Checkouts": [{ workspace: "shop", project: "shop", branch: "main", address: "github.com/example/shop", files: 0, published: true, ahead: 0, behind: 0 }],
  "Board.Branches": { default: "main", branches: ["main", "fix/checkout-rounding", "feature/search"] },
  "Board.Requests": [{ number: 52, title: "Faster product search", branch: "feature/search", author: "sam", url: "" }],
  "Remotes.List": [], "Remotes.Look": { computer: "Mac Studio", list: [{ ...remote, id: "studio:main" }], states: [{ workspace: "studio:main", status: { state: "running" } }] },
  "Remotes.Call": null, "Links.List": { links: [], addresses: [] }, "Proxies.Proxy": { on: false, address: "127.0.0.1:52010" }, "Setup.State": {}, "Browser.Reset": null,
};

export const Call = { ByName: async (name) => {
  const key = name.split("/").pop().split(".").slice(1).join(".");
  if (!(key in answers)) console.warn("demo.js has no answer for", key);
  return structuredClone(answers[key] ?? null);
} };
export const Events = { On: (name, f) => { (handlers[name] ??= []).push(f); return () => {}; }, Emit() {} };
export const Browser = { OpenURL() {} }, Clipboard = { SetText() {} }, Window = {};

const green = (s) => `\x1b[32m${s}\x1b[0m`, blue = (s) => `\x1b[1;36m${s}\x1b[0m`, dim = (s) => `\x1b[90m${s}\x1b[0m`;
const screen = [
  "\x1b]0;/projects/shop\x07" + `${blue("shop")} on ${green("main")}`, `${green("❯")} go test ./...`,
  "ok  \tshop/cart\t0.412s", "ok  \tshop/checkout\t0.873s", "ok  \tshop/search\t0.236s", "",
  `${blue("shop")} on ${green("main")}`, `${green("❯")} docker compose up -d`,
  ` ${green("✔")} Container shop-db     ${green("Started")}`, ` ${green("✔")} Container shop-cache  ${green("Started")}`, ` ${green("✔")} Container shop-web    ${green("Started")}`, "",
  `${blue("shop")} on ${green("main")}`, `${green("❯")} kubectl get pods`,
  dim("NAME                       READY   STATUS    AGE"), "shop-6d5f7c9b8-x2kq4       1/1     Running   2h", "payments-7c9d4f5b6-m8wzn   1/1     Running   2h", "",
  `${blue("shop")} on ${green("main")}`, `${green("❯")} `,
].join("\r\n");
export function Stream() {
  const s = { OPEN: 1, readyState: 1, send() {}, close() {} };
  setTimeout(() => { s.onopen?.(); s.onmessage?.({ data: new TextEncoder().encode(screen).buffer }); }, 100);
  return s;
}

const still = document.createElement("style"); // a picture must not catch a colour halfway
still.textContent = "* { transition: none !important; }";
document.head.append(still);

const at = (selector) => document.querySelector(selector);
setTimeout(() => {
  for (const id of ["shop", "docs-site"]) emit("status", { workspace: id, status: { state: "running" } });
  emit("remotes", [{ name: "studio", state: "connected", computer: "Mac Studio", address: "192.168.1.30:47600" }]);
}, 800);
setTimeout(() => [...document.querySelectorAll("#workspace-list .pick")].find((b) => b.title === "/projects/shop")?.click(), 1600);
setTimeout(() => { if (!at("#tabs .tab:not([hidden])")) at("#add").click(); }, 2000);
setTimeout(() => at(`#rail [data-view=${q.get("view")}]`).click(), 3000);
setTimeout(() => {
  if (q.get("sheet")) [...document.querySelectorAll(".sections button")].find((b) => b.offsetParent && b.textContent.startsWith(q.get("sheet")))?.click();
  if (q.get("part")) [...document.querySelectorAll("button")].find((b) => b.offsetParent && b.textContent === q.get("part"))?.click();
  if (q.get("tab")) at(`#${q.get("tab")}`).click();
  if (q.get("view") === "projects") [...document.querySelectorAll("#projects button")].find((b) => b.textContent.startsWith("shop"))?.click();
  if (q.get("view") === "netrules") document.querySelectorAll("#netrules .program .pick")[q.get("pick") ?? 0]?.click();
  if (q.get("host")) [...document.querySelectorAll("#netrules .program li .pick")].find((b) => b.textContent.startsWith(q.get("host")))?.click();
  if (q.get("domain")) at("#netrules .domains .allow").click();
  if (q.get("page")) at(`#netrules [value=${q.get("page")}][role=tab]`).click();
  if (q.get("view") === "desk") at("#show-traffic").click();
}, 4000);
setTimeout(() => { if (q.get("view") === "desk") document.querySelectorAll("#programs .pick").forEach((b) => b.click()); }, 5000);
