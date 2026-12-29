package files

import (
	"errors"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var shFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

// trash moves path to the Recycle Bin, as Explorer does.
func trash(path string) error {
	from, err := windows.UTF16FromString(filepath.Clean(path))
	if err != nil {
		return err
	}
	from = append(from, 0) // the end of a list with one path
	const remove, undo, noConfirm, silent, noErrors, warnForGood = 3, 0x40, 0x10, 4, 0x400, 0x4000
	op := struct { // SHFILEOPSTRUCTW of a 64-bit Windows
		window   uintptr
		what     uint32
		from, to *uint16
		flags    uint16
		aborted  int32
		names    uintptr
		title    *uint16
	}{what: remove, from: &from[0], flags: undo | noConfirm | silent | noErrors | warnForGood}
	if code, _, _ := shFileOperation.Call(uintptr(unsafe.Pointer(&op))); code != 0 || op.aborted != 0 {
		return errors.New("Windows did not move it to the Recycle Bin")
	}
	return nil
}
