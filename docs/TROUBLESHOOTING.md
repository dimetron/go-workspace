# Troubleshooting

## Kubernetes pods restart, or its API is slow, while the Mac builds something

The build takes the processor time of the workspace. Start large builds with `taskpolicy -c utility`, for example
`taskpolicy -c utility go test ./...`. Why, and what we measured, is in
[DOCKER_K3S.md](DOCKER_K3S.md#when-the-mac-is-busy).

## Some hosts hang

A firewall for programs on the Mac, such as Little Snitch, sees the traffic of all
workspaces as that of one program, `Contents/Helpers/go-workspace` in the app. Until it has
a rule, connections hang without an error, and a new build may need a new rule. Allow
that program all outgoing connections, and use the rules of the workspace instead.

## Logs

The app keeps what it and its guests say in `~/Library/Logs/go-workspace`:

| File | What is in it |
| :--- | :--- |
| `app.log` | The app: guests that start, stop or end unexpectedly, failed shares, panics. Moved to `app.log.1` beyond 16 MB |
| `guests/WORKSPACE/TIME.log` | One run of a guest: the exact helper command, gvx's kernel log and errors, and how it ended (`exit status 1`, `signal: killed`) and whether the app asked. The last 10 runs are kept, 256 MB each |
| `guests/WORKSPACE/latest.log` | A link to the newest run |

Lines that start with `[go-workspace …]` are the app's own; the rest is the helper's
standard error. gvx's kernel log is on at level 1 (`GVX_DEBUG_LOG=1`): why process 1
ended, and the watchdog's reports of stuck tasks. For more, set a level before the app
starts, then start the workspace again:

```sh
launchctl setenv GVX_DEBUG_LOG 2     # debug lines, such as unresolved page faults
launchctl setenv GVX_STRACE 1        # every system call of the guest; large
launchctl unsetenv GVX_DEBUG_LOG; launchctl unsetenv GVX_STRACE   # the default
tail -f ~/Library/Logs/go-workspace/guests/main/latest.log
```

A crash of the app itself is in `~/Library/Logs/DiagnosticReports/go-workspace-*.ips`.

## Profiles

The app serves Go profiles (pprof) on port 6060 of this Mac, for itself and for the
helper of each running workspace, which holds the Linux kernel. `ID` is the `id` in
`go-workspace workspace list`; the first workspace is `main`.

```sh
go tool pprof http://127.0.0.1:6060/debug/pprof/heap                              # the app
go tool pprof 'http://127.0.0.1:6060/workspace/ID/debug/pprof/profile?seconds=10' # processor time of a workspace
launchctl setenv GO_WORKSPACE_PPROF 127.0.0.1:6070   # another port, or "off"; then restart the app
```

Only this Mac reaches the port, and programs in a workspace do not. The heap profile
covers the Go memory of a process, not the memory of the Linux programs.
