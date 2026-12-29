package applog

import (
	"os"

	"golang.org/x/sys/windows"
)

// dup2 is for the file of standard error only: Go looks its handle up again when
// it writes a panic.
func dup2(from, _ int) error {
	if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(from)); err != nil {
		return err
	}
	os.Stderr = os.NewFile(uintptr(from), "app.log")
	return nil
}
