# ADR: Projects, tasks and sync

Status: accepted, 2026-12-28

## Context

Work starts from a repository and a branch, not from an empty sandbox. The app
needs a list of repositories that outlives workspaces, and a place to plan.

## Decisions

**A project is an address with tasks and milestones**, in `projects.json` on this
Mac. It is not tied to a workspace, so deleting one loses no plans. Clones that
the app finds in running workspaces are offered to add.

**One list needs no repository.** Local tasks is always there, first and chosen by
default. It is in an SQLite database, `tasks.db` beside `projects.json`, readable only by
the user. `modernc.org/sqlite` is SQLite translated to Go, as the app is built without
C. Each change is one transaction, which writes only the rows that differ. The database
opens with the first use, so a damaged one is shown on the board, and does not keep the
app from starting. Repositories stay in `projects.json`: moving them gains nothing yet.
"Start work" on a local task asks for the repository. The command line and other Macs
do not see the list.

**A workspace starts from a project and a branch.** One dialog takes a branch,
task or pull request, and makes a new workspace or uses one that exists. There
it clones the repository, or adds a worktree if it is cloned already. A new
branch starts from the branch that is chosen and stays local until published.

**Branches and requests come from the server**, so no workspace has to run.
`git ls-remote` runs on the Mac with the user's login, outside any repository, as
a repository's own settings could name commands. Only `https` and `ssh` are allowed.

**GitHub and GitLab through `gh` and `glab`.** The app never sees a token.

**Sync goes both ways, only on request.** For each linked task, the app keeps what
the issue was like at the last sync. What changed on the server is taken over;
what changed only here is sent. If both changed, the server wins. Title,
milestone and open or closed are synced. The columns between To do and Done, notes
and the order stay here. A change that the server refuses is sent again next time.

**Nothing is published by itself.** A task becomes an issue only with "Create
issue". Deleting a task leaves its issue alone, and it does not come back.

**Branch sync never merges and never forces.** It publishes, pushes or
fast-forwards. If both sides have new commits, it says so and stops.

## Consequences

- Open issues are read up to 1,000. Assignees, labels and comments are not shown.
- A task in progress moves to In review when its branch has an open request.
- Tested: both services against a stand-in server, reading from public GitHub
  repositories, and branch sync with a git server in a guest. Writing to the real
  GitHub, and all of GitLab, were not tested.
