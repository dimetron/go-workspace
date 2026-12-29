package files

import (
	"io/fs"
	"syscall"
)

// isHidden is about what Explorer does not show, such as NTUSER.DAT and the
// links with the names that old versions of Windows used.
func isHidden(e fs.DirEntry) bool {
	info, err := e.Info()
	if err != nil {
		return false
	}
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&(syscall.FILE_ATTRIBUTE_HIDDEN|syscall.FILE_ATTRIBUTE_SYSTEM) != 0
}
