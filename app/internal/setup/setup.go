// Package setup tells what this computer still needs to run Linux, and arranges
// it. Only Windows needs something.
package setup

import (
	"errors"
	"os"
	"path/filepath"

	"go-workspace/app/internal/guest"
)

// State is what the window shows instead of the button that starts Linux.
type State struct {
	// Step is what to do next: nothing, "enable" (switch the hypervisor on),
	// "restart" (Windows has to), or "none" (this computer has no hypervisor).
	Step string `json:"step"`
	// Choice says that there is a compatibility mode here, and Compatible that
	// it is on. It runs Linux without the hypervisor, which only that isolates
	// from Windows.
	Choice     bool `json:"choice"`
	Compatible bool `json:"compatible"`
}

// Setup is a service of the window. Other computers must not use it.
type Setup struct {
	file string // is there while the compatibility mode is on
}

func New(dir string) *Setup {
	s := &Setup{file: filepath.Join(dir, "compatibility-mode")}
	if _, err := os.Stat(s.file); err == nil && hasChoice {
		guest.Compatible.Store(true)
	}
	return s
}

func (s *Setup) State() State {
	return State{Step: step(), Choice: hasChoice, Compatible: guest.Compatible.Load()}
}

// SetCompatible applies to workspaces that start from now on.
func (s *Setup) SetCompatible(on bool) error {
	if !hasChoice {
		return errors.New("this system does not need it")
	}
	var err error
	if on {
		if err = os.MkdirAll(filepath.Dir(s.file), 0o700); err == nil {
			err = os.WriteFile(s.file, nil, 0o600)
		}
	} else if err = os.Remove(s.file); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil {
		guest.Compatible.Store(on)
	}
	return err
}

// Enable switches the hypervisor on. Windows asks for an administrator.
func (*Setup) Enable() error { return enable() }

// Restart restarts the computer.
func (*Setup) Restart() error { return restart() }
