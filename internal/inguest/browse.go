package inguest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go-workspace/internal/tabs"
)

const browseUsage = `usage: browser COMMAND

Use tabs of the go-workspace window. Pages load over the network of this workspace,
so localhost is the workspace. Only tabs that were opened with this command can be
used. They share cookies with each other, and not with the tabs of the user.

  open ADDRESS      open a tab, wait for the page, and print: ID, address, title
  go ID ADDRESS     go to another page in a tab, and print the same
  text ID           print what the page says, after its scripts ran
  html ID           print the HTML of the page, after its scripts ran
  list              print all tabs, one on each line
  close ID          close a tab

  browser open localhost:3000
  browser text 3
`

// askTimeout is longer than the app waits for a page.
const askTimeout = time.Minute

// offerTabs takes requests for browser tabs on a Unix socket. The app is at the
// other end of standard input and output.
func offerTabs(ctx context.Context, socket string) error {
	os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { os.Stdin.Close() })
	return tabs.Serve(l, os.Stdin, os.Stdout)
}

// browse is the command browser, run in the folder dir. It returns the exit code.
func browse(ctx context.Context, socket, dir string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, browseUsage)
		return 0
	}
	r, err := browseRequest(args)
	if err != nil {
		fmt.Fprintf(stderr, "browser: %v\n\n%s", err, browseUsage)
		return 2
	}
	if rest, ok := strings.CutPrefix(dir, "/projects/"); ok {
		r.Project, _, _ = strings.Cut(rest, "/")
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	a, err := tabs.Ask(ctx, socket, r)
	for _, t := range a.Tabs {
		fmt.Fprintf(stdout, "%d\t%s\t%s\n", t.ID, oneLine(t.URL), oneLine(t.Title))
	}
	if a.Text != "" {
		fmt.Fprintln(stdout, strings.TrimSuffix(plain(a.Text), "\n"))
	}
	if a.Cut {
		fmt.Fprintln(stderr, "browser: the page is longer, this is only its start")
	}
	if err != nil {
		fmt.Fprintln(stderr, "browser:", err)
		return 1
	}
	return 0
}

func browseRequest(args []string) (r tabs.Request, err error) {
	r.Do, args = args[0], args[1:]
	wants := map[string][]string{tabs.Open: {"ADDRESS"}, tabs.Go: {"ID", "ADDRESS"}, tabs.Text: {"ID"}, tabs.HTML: {"ID"}, tabs.List: {}, tabs.Close: {"ID"}}
	names, known := wants[r.Do]
	if !known {
		return r, fmt.Errorf("there is no command %q", r.Do)
	}
	if len(args) != len(names) {
		return r, errors.New("use: " + strings.Join(append([]string{"browser", r.Do}, names...), " "))
	}
	for i, name := range names {
		if name == "ADDRESS" {
			r.Address = args[i]
		} else if r.ID, err = strconv.Atoi(args[i]); err != nil || r.ID < 1 {
			return r, errors.New("the ID of a tab is a number, which open and list print")
		}
	}
	return r, nil
}

// plain removes what a page could use to control the terminal.
func plain(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, s)
}

func oneLine(s string) string { return strings.Join(strings.Fields(plain(s)), " ") }
