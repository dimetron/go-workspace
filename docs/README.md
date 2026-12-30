# Documentation

## To use it

| | |
|---|---|
| [Using the app](USING.md) | every screen, with pictures |
| [Command line](CLI.md) | control the app from a shell or a script |
| [Docker, k3s and isolation](DOCKER_K3S.md) | what a container sees, shared folders, what is fast |
| [Networking](NETWORKING.md) | what a workspace can reach, and which way addresses go |
| [Troubleshooting](TROUBLESHOOTING.md) | what is slow or hangs, logs and profiles |

## To change it

| | |
|---|---|
| [Architecture](ARCHITECTURE.md) | processes, modules, seams and paths, with diagrams |
| [Glossary](../GLOSSARY.md) | what the words mean |
| [Files and folders](app/LAYOUT.md) | the app, its data and the source |
| [Contributing](../CONTRIBUTING.md) | set up, tests and rules |
| [Security](../SECURITY.md) | what counts as a vulnerability |

## Decision records

Each says what was decided, why, what was rejected and what it costs.

| | The decision that surprises most |
|---|---|
| [App](app/ADR.md) | a workspace is one guest process, and projects are clones inside it |
| [Docker and k3s](addons/ADR.md) | both share one containerd, so a built image runs as a pod at once |
| [Command line](cli/ADR.md) | it wraps `rungvx` instead of using gvx's lower level |
| [Guest image](image/ADR.md) | our own guest builds it, so nobody needs Docker |
| [Network rules](netwatch/ADR.md) | they run on the Mac's side, where root in a workspace cannot switch them off |
| [iPhone](phone/ADR.md) | nothing ever falls back from the phone to the Mac's network |
| [Projects and tasks](projects/ADR.md) | a project does not belong to a workspace |
| [Remote servers](remote/ADR.md) | a port of the app itself, not SSH |
| [SSH keys](sshagent/ADR.md) | the agent is lent, the keys never move |

## Research

[A newer kernel version for gvx](research/KERNEL_UPGRADE.md): what it would take.
