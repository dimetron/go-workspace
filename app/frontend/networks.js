// Which network a host is in, as far as its address and the subnets that the app
// knows tell.

// The order is the one of the lists.
export const networks = [
  { id: "cluster", name: "Cluster", about: "Pods and services of k3s in this workspace" },
  { id: "mac", name: "This computer", short: "Computer", about: "The computer that runs the workspace, and the DNS that it offers" },
  { id: "local", name: "Local network", short: "LAN", about: "The subnets that the computer is connected to" },
  { id: "tailnet", name: "Tailnet", about: "Addresses of Tailscale. What its programs send to reach them counts where it goes." },
  { id: "private", name: "Other private network", short: "Private", about: "Private addresses behind a router or a VPN, such as an intranet or a lab" },
  { id: "internet", name: "Internet", about: "Public addresses, and names without a known address" },
];
const place = new Map(networks.map((n, i) => [n.id, { ...n, place: i }]));
export const networkOf = (id) => place.get(id);

function number(address) {
  const parts = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(address);
  return parts && parts.slice(1).every((p) => p < 256) ? parts.slice(1).reduce((n, p) => n * 256 + Number(p), 0) : null;
}

// inSubnet is for IPv4 only.
export function inSubnet(address, subnet) {
  const [net, bits = 32] = subnet.split("/");
  const a = number(address), b = number(net), size = 2 ** (32 - bits);
  return a !== null && b !== null && Math.floor(a / size) === Math.floor(b / size);
}

const within = (address, ...subnets) => subnets.some((s) => inSubnet(address, s));
const under = (name, ...domains) => domains.some((d) => name === d || name.endsWith("." + d));

// classify returns the ID of a network, and the subnet of the Mac if that is why.
// host is a name, an address or a subnet; interfaces are those of the Mac.
export function classify(host, address, interfaces = []) {
  const name = host.toLowerCase().replace(/^\*\./, "");
  if (under(name, "cluster.local")) return { id: "cluster" };
  if (under(name, "ts.net")) return { id: "tailnet" };
  const a = (address || name).toLowerCase().replace(/^::ffff:(?=\d+\.)/, "").split("/")[0];
  if (number(a) !== null) {
    if (within(a, "10.42.0.0/16", "10.43.0.0/16")) return { id: "cluster" };
    if (within(a, "127.0.0.0/8", "10.0.2.0/24") || interfaces.some((i) => i.address === a)) return { id: "mac" };
    if (within(a, "100.64.0.0/10")) return { id: "tailnet" };
    const by = interfaces.find((i) => i.subnet && inSubnet(a, i.subnet));
    if (by) return { id: "local", detail: `${by.label || by.name}, ${by.subnet}` };
    if (within(a, "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255")) return { id: "local" };
    return { id: within(a, "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16") ? "private" : "internet" };
  }
  if (a.includes(":")) {
    if (a === "::1") return { id: "mac" };
    if (a.startsWith("fd7a:115c:a1e0:")) return { id: "tailnet" };
    if (/^(fe[89ab]|ff)/.test(a)) return { id: "local" };
    return { id: /^f[cd]/.test(a) ? "private" : "internet" };
  }
  if (under(name, "localhost", "host.docker.internal")) return { id: "mac" };
  if (under(name, "local")) return { id: "local" };
  return { id: !name.includes(".") || under(name, "lan", "internal", "home.arpa") ? "private" : "internet" };
}
