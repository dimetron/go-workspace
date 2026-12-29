// Package macshell opens shells on this Mac itself, outside every workspace.
//
// Such a shell can do whatever the user can. The window of the app may use it, and
// another Mac only through a link for which the user has allowed it.
package macshell

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"go-workspace/app/internal/guest"
)

// Place is what a terminal gives in place of the ID of a workspace. No
// workspace can have it as its ID.
const Place = "@mac"

// Terminal connects c to a new login shell in the home folder until either
// side ends. The first frame may give it a name after the place, for Folder.
func Terminal(c guest.Conn, first []byte) error {
	name := ""
	if len(first) > 0 {
		_, name, _ = strings.Cut(string(first[1:]), "/")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cmd := shell(c.Context())
	cmd.Dir = home
	cmd.Env = environment(os.Environ())
	cmd.WaitDelay = 2 * time.Second
	if name == "" {
		return guest.Attach(c, cmd)
	}
	defer shells.Delete(name)
	return guest.AttachTo(c, cmd, func() { shells.Store(name, cmd.Process.Pid) })
}

// shells has the process of each terminal that the page has named.
var shells sync.Map

// Folder is where the shell of a terminal is now.
func Folder(name string) (string, error) {
	pid, ok := shells.Load(name)
	if !ok {
		return "", errors.New("this terminal has ended")
	}
	return folderOf(pid.(int))
}

// environment is that of the app, as a terminal has it. An app that the Finder
// opened has no language, and then programs garble everything but ASCII.
func environment(env []string) []string {
	out := []string{}
	language := false
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		switch name {
		case "TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERM_SESSION_ID":
			continue
		case "LANG", "LC_ALL", "LC_CTYPE":
			language = language || value != ""
		}
		out = append(out, e)
	}
	if !language {
		out = append(out, "LC_CTYPE=UTF-8")
	}
	return append(out, "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=go-workspace")
}
