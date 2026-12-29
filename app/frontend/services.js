// The calls to the Go side. A workspace of another Mac has an ID such as
// work:main, and calls about it go to the app there.
import { Call } from "/wails/runtime.js";

const packages = { Workspaces: "workspace", Projects: "project", Board: "project", Browser: "browser", Remotes: "remote", Links: "remote", Proxies: "proxy", Mac: "files", Setup: "setup" };
const service = (name) => (method, ...args) => Call.ByName(`go-workspace/app/internal/${packages[name]}.${name}.${method}`, ...args);

export const board = service("Board");
export const browser = service("Browser");
export const remotes = service("Remotes");
export const links = service("Links");
export const setup = service("Setup");
export const proxies = service("Proxies");

// hostOf returns the name of the server of an ID, or nothing for this Mac.
export const hostOf = (id) => (id.includes(":") ? id.slice(0, id.indexOf(":")) : "");

async function send(host, name, method, args) {
  if (!host) return service(name)(method, ...args);
  const answer = await remotes("Call", host, name, method, args);
  const makes = name === "Workspaces" && ["Create", "Duplicate"].includes(method);
  return makes ? { ...answer, id: `${host}:${answer.id}` } : answer;
}

// The first argument of these is the ID of a workspace, if they have any.
const routed = (name) => (method, ...all) => {
  if (!all.length) return service(name)(method); // Wails refuses even an empty argument too many
  const [id = "", ...args] = all;
  const host = hostOf(id);
  return send(host, name, method, [host ? id.slice(host.length + 1) : id, ...args]);
};
export const call = routed("Workspaces");
export const project = routed("Projects");

// mac is about the files of a Mac outside its workspaces.
export const mac = (host, method, ...args) => send(host, "Mac", method, args);

// on asks a Mac about itself: this one, or the one of a server.
export const on = (host, method, ...args) => send(host, "Workspaces", method, args);
