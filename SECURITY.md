# Security

Please report a vulnerability in private, with **Report a vulnerability** on the Security
tab of this repository, and not in a public issue. Say which version you use, what an
attacker needs, and how to repeat it.

## What counts

A workspace is meant to keep its programs away from the Mac. These are vulnerabilities:

- a program in a workspace reads or changes files of the Mac that are not shared with it
- it reaches the network past the rules of its workspace
- it gets a private key: keys stay on the Mac, a workspace only asks for signatures
- someone without a link uses a Mac that shares its workspaces

## What does not

- **Terminals of the Mac** ("This Mac") are not in a sandbox. They can do whatever you can.
- **Whoever has a link** of Remote servers has a shell in every workspace of that Mac, until
  you revoke it. Treat a link like a password.
- **Published ports.** What listens on a port in a workspace can be reached from your network, as the Mac
  offers it on all its addresses. Only the k3s API and Docker's socket stay on the Mac.
- **Containers in one workspace** share its kernel. Use another workspace for what must be apart.
- **Compatibility mode** on Windows runs without the hypervisor, and says so before you allow it.

The isolation is that of [gvx](https://github.com/gfire-sigs/gvx), a port of gVisor's kernel.
More is in [docs/DOCKER_K3S.md](docs/DOCKER_K3S.md) and [docs/NETWORKING.md](docs/NETWORKING.md).
