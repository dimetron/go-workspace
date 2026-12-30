# Contributing

Issues and pull requests are welcome. For a larger change, open an issue first.

## Set up

You need Apple silicon, macOS 14 or newer, Go (the version in `go.mod`) and
[Task](https://taskfile.dev). Then:

```sh
task            # lists all tasks
task test       # unit tests; needs no guest
task app        # builds build/go-workspace.app; the first image takes about 10 minutes
```

There are two Go modules: the root (command line, network rules, program in the guest) and
`app/` (the window). Neither uses cgo. Both take gvx from the fork named in the `replace`
line of `go.mod`; keep the two lines the same.

## Before you send a change

- `gofmt`, `go vet ./...` and `task test` are clean, in both modules.
- A change to workspaces, Docker, k3s, shares or networking also has a live test. These start
  real workspaces, download packages and take minutes:

  ```sh
  cd app
  GO_WORKSPACE_LIVE=1 go test -tags production,purego -run TestLiveTools ./internal/workspace
  ```

- A decision that someone could question later is in the `ADR.md` of its part, in `docs/`.
- No keys, logins, host names or addresses of your own, also not in tests. Use `example.com`,
  `192.168.1.0/24` and `/Users/you`.

Write comments that say why, in plain words. Prefer the standard library and little code.
