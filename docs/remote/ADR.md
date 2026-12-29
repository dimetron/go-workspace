# Workspaces of other Macs

`app/internal/remote`: one window shows and uses the workspaces of several Macs.

## Decisions

**The app's own port, not SSH.** The apps talk to each other directly over TLS 1.3. The app
takes port 47600, or 47601, 47602 or any free one if that is in use, and keeps it. No SSH server, account or key is needed on either side. The app
listens only while there is a link, and only on `127.0.0.1` if all links are for this computer.

**A link is the permission.** It holds the address, the hash of the certificate and a secret. The
other app accepts only that certificate, so nobody between the two can read along or take the
place of the Mac. The Mac keeps only the hash of the secret, so a link is shown once. The
app that uses a link keeps the secret in its login keychain. Each link can be revoked
on its own, which also cuts what uses it at that moment.

**The app of the other Mac does the work.** The window sends the same calls as to its own app.
A workspace of the server `work` has the ID `work:main` here; the part before the colon says where
a call goes (`frontend/services.js`, `remotes.go`). Terminals and browser tabs go through the
same connection. Browser tabs load pages from the network of the remote workspace.

**A list says what a link allows** (`peerMethods` in `peer.go`). Everything else is refused:
sharing a folder of the Mac, its `docker` and `kubectl` defaults, the task board, and disk and
resource figures.

**A terminal of the Mac itself needs a second yes.** Each Mac in the list has an entry Terminal.
Through a link it opens only if the user of that Mac has switched on Terminal for that link
(Remote servers, Manage). It is off for new links and for those from before, since a shell outside
the sandboxes can do all that the user can. Switching it off cuts the connections of the link, which
ends open shells. The check is on the side of the Mac that gives the shell (`peer.terminal`).
Every such terminal is in its `app.log`.

**Files and the browser are those of the other computer.** Previews, the editor and the file tree read
and write there (`Load`, `Bytes`, `Save`), and a browser tab uses the network there, so `localhost` is
the remote one. A tab in the Terminal entry of a computer uses the network of the computer itself. That
needs the same permission as its terminal, as do its files.

**The two apps can have different versions.** A method that the other app does not know yet ends in a
known answer (`notForOthers`). Text files then open read-only through `Read`, which was always there. All
else says which computer has to be updated (`Remotes.older`).

## Consequences

- **Whoever has a link is root in every workspace of that Mac**, can delete them, and can
  read the folders shared with them. They can also turn on the use of its SSH keys in a
  workspace; what the agent asks before each use, such as 1Password's question, still applies.
  Send links only over a channel that you trust.
- A link has no expiry date. Revoke those that you do not use.
- The other Mac must be awake with go-workspace running. The window connects again by itself.
- The macOS firewall may ask once whether go-workspace may accept connections.
- An address of a link that changes, such as one from DHCP, needs a new link. A Tailscale
  address stays the same.
- There is no access from a plain web browser.
