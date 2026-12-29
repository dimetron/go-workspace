package files

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// trash moves path to the trash of the desktops (freedesktop.org), from where
// it can be taken back also without one.
func trash(path string) error {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		data = filepath.Join(home, ".local/share")
	}
	in := filepath.Join(data, "Trash")
	for _, d := range []string{"files", "info"} {
		if err := os.MkdirAll(filepath.Join(in, d), 0o700); err != nil {
			return err
		}
	}
	name := filepath.Base(path)
	for n := 2; ; n++ {
		// Making the note reserves the name.
		note := filepath.Join(in, "info", name+".trashinfo")
		f, err := os.OpenFile(note, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			name = fmt.Sprintf("%s.%d", filepath.Base(path), n)
			continue
		}
		if err != nil {
			return err
		}
		if err = write(f, fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", (&url.URL{Path: path}).EscapedPath(), time.Now().Format("2006-01-02T15:04:05"))); err == nil {
			err = os.Rename(path, filepath.Join(in, "files", name))
		}
		if err != nil {
			os.Remove(note)
		}
		if errors.Is(err, syscall.EXDEV) {
			return errors.New("it is on another disk than the trash: delete it in a terminal")
		}
		return err
	}
}
