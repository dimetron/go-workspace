//go:build unix

package guest

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

type ptyTerminal struct {
	*os.File
	cmd *exec.Cmd
}

// startTerminal starts cmd in a terminal of its own.
func startTerminal(cmd *exec.Cmd, cols, rows uint16) (terminal, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return ptyTerminal{f, cmd}, nil
}

func (t ptyTerminal) Resize(cols, rows uint16) error {
	return pty.Setsize(t.File, &pty.Winsize{Cols: cols, Rows: rows})
}

func (t ptyTerminal) Wait() error { return t.cmd.Wait() }

func noWindow(*exec.Cmd) {}
