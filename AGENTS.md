# For agents

Read [CONTRIBUTING.md](CONTRIBUTING.md) first: how to build and test, and what a change needs.
[GLOSSARY.md](GLOSSARY.md) has the words to use, and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) shows where things are.

## Work in progress has a worktree of its own

Make each feature or fix in its own git worktree and branch, not in the main checkout. Its owner may have
changes there that are not committed, and several features can go on at once.

```sh
git fetch origin
git worktree add -b NAME ../go-workspace-worktrees/NAME origin/main
```

- One feature for each worktree, branch and pull request. Start from `origin/main`, not from another feature,
  unless it needs that one.
- Leave the main checkout as it is: do not switch its branch, stash, or commit what you find there.
- Commit work in progress on the branch of the worktree, so that it is not lost with the folder.
- A new worktree has no guest image, and building one takes about 10 minutes. If the change is not about the
  image or the program in the guest, live tests can use the tool and the image of the main checkout:

  ```sh
  cd app
  GO_WORKSPACE_LIVE=1 GO_WORKSPACE_TOOL=MAIN/go-workspace GO_WORKSPACE_IMAGE=MAIN/linux/image.tar \
    go test -tags production,purego -run TestLiveForward ./internal/workspace
  ```

  `MAIN` is the absolute path of the main checkout.
- Once the pull request is merged, remove both: `git worktree remove ../go-workspace-worktrees/NAME` and
  `git branch -d NAME`. If git refuses, something is not committed or not merged: look, and do not force it.

There is only one installed app, and it holds the running workspaces. Ask before you quit or replace it.
