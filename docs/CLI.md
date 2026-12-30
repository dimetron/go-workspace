# Command line

The tool is in the app, at `Contents/Helpers/go-workspace`. It controls the app that is
running, over a socket that only your user can open.

```sh
go-workspace workspace list
go-workspace workspace create "Try it" --project shop --branch my-idea --from main
go-workspace workspace exec try-it -p shop -- go test ./...
go-workspace workspace shell try-it
go-workspace workspace pause try-it           # and resume
go-workspace workspace stop try-it
go-workspace workspace remove try-it          # asks first; --yes for scripts

go-workspace project add https://github.com/OWNER/shop
go-workspace project open shop --in main --branch fix/leak
go-workspace project list --in main
go-workspace project sync shop
go-workspace project remove shop            # forgets it and its tasks
```

`exec` passes on its input, output and exit code. `list --json` is for scripts.
`sandbox` and `ws` also mean `workspace`.

How it reaches the app is in [ARCHITECTURE.md](ARCHITECTURE.md#seams).

## A proxy and links

`go-workspace proxy` opens the network of a workspace for other programs, see
[NETWORKING.md](NETWORKING.md#other-programs-through-a-workspace). `go-workspace link` makes and revokes links
to this computer, which is how a [server without a window](../app/server/main.go) gets one.

## One guest without the app

```sh
task build
./go-workspace shell                      # a shell in the image of the app
./go-workspace shell --local-subnet 192.168.1.0/24
./go-workspace run -it alpine sh          # any image; options as in rungvx
```
