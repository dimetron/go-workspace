# ADR: The user's SSH keys and git settings

Status: accepted, 2026-12-28

## Context

Cloning private repositories, pushing and signing commits need the user's keys.
A workspace must be able to use them without having them.

## Decisions

**Lend the agent, not the keys.** `ssh` in the workspace talks to
`/run/ssh-agent.sock`. `go-workspace-guest agent` passes the requests to the app, which asks
the agent of the Mac (`internal/sshagent`). Private keys never leave it.

**Only listing and signing.** The app refuses everything else, so a workspace
cannot add, delete or lock keys. Sizes and the number of connections are limited.

**The agent is the one that `ssh` on the Mac uses**: `IdentityAgent` from
`~/.ssh/config`, then `SSH_AUTH_SOCK`, then 1Password's usual socket. The first
one with keys wins.

**Settings are translated, not copied.** From `~/.ssh/config` come hosts, names,
ports, jump hosts and similar, with the public half of each `IdentityFile`. From
`~/.gitconfig` come name, email, aliases, address rewrites and behaviour. Lists
in `app/internal/guest/identity.go` say what is allowed. Commands of the Mac, credential
helpers, headers, addresses with a token, agent forwarding and `Match` blocks
stay out. `known_hosts` is copied, so that servers are checked as on the Mac.
All of it is in `/etc` of the workspace, so files in `/root` can overrule it.

**A full copy of `~/.ssh/config` is a switch of its own**, off by default. It needs the first
one. All lines are there, also commands and `Match` blocks, which then run in the workspace; what
they start must exist there. The socket of 1Password in
`IdentityAgent` or `ForwardAgent` becomes the one that lends its keys to the workspace; `none` stays.
An `IdentityFile` leads to the public half, so that ssh asks 1Password for that key and not for all,
of which a server takes only a few. `UseKeychain`, `ControlPath` and similar become comments,
because `ssh` on Linux stops at the first, and the others name files of the Mac. 1Password's own
bookmarks in `~/.ssh/1Password` come too. Included files in `~/.ssh` come too, others not. The copy
is in `/run`, with a link at `~/.ssh/config`, so it does not get into snapshots and duplicates. A
file that the workspace already has there is left alone. Another Mac cannot switch it on.

**Commits are signed as on the Mac** if that is done with an SSH key. OpenPGP
signing is left out.

**Off by default, for each workspace.** The clone form offers it when a repository
needs a sign-in. It applies at once. A duplicate of a workspace has it off.

**Cloning tries both addresses.** If `https://` fails, it tries `git@`, and the
other way round.

## Consequences

- While it is on, **every program in the workspace can sign with the keys**, as
  with `ssh -A`. 1Password asks before it does; how often is set there. The agent
  of macOS never asks. Leave it off where untrusted code runs.
- The workspace can read the names in the SSH configuration and `known_hosts`.
- A key that is only a file must be added to an agent first: `ssh-add`.
- `includeIf` in the git settings is not followed for folders.
- Changes on the Mac arrive at the next start, or when the switch is used.
- Tested with OpenSSH's agent. 1Password was not tested, as only its owner can
  approve its requests.
