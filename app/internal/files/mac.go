package files

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"go-workspace/app/internal/macshell"
)

// Mac is the files of this computer itself, outside every workspace, for the
// panel next to its terminals. It can do no more than such a terminal, and
// another computer may use it only if its link gives terminals too.
type Mac struct{}

// Folder is a folder of the Mac with what is in it.
type Folder struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
}

func full(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/') {
		path = home + rest
	}
	if path == "" {
		path = home
	}
	if runtime.GOOS == "windows" && len(path) == 2 && path[1] == ':' {
		path += "/" // a drive
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("this is not a full path")
	}
	return filepath.Clean(path), nil
}

// List shows a folder. Without a path it is the home folder.
func (*Mac) List(path string) (Folder, error) {
	path, err := full(path)
	if err != nil {
		return Folder{}, err
	}
	list, err := os.ReadDir(path)
	if err != nil {
		return Folder{}, plain(err)
	}
	f := Folder{filepath.ToSlash(path), []Entry{}} // the page knows only this form
	for _, e := range list {
		dir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			s, err := os.Stat(filepath.Join(path, e.Name()))
			dir = err == nil && s.IsDir()
		}
		f.Entries = append(f.Entries, Entry{Name: e.Name(), Dir: dir, Hidden: isHidden(e)})
	}
	Sort(f.Entries)
	return f, nil
}

// Where is the folder that a terminal is in now. The page names its terminals.
func (*Mac) Where(terminal string) (string, error) { return macshell.Folder(terminal) }

// open opens a regular file. A pipe or a device would never end.
func open(path string) (*os.File, error) {
	path, err := full(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, plain(err)
	}
	if s, err := f.Stat(); err != nil || !s.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("this is not a regular file")
	}
	return f, nil
}

func read(path string, most int64) ([]byte, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, most+1))
}

// Load returns a file to edit.
func (*Mac) Load(path string) (Text, error) {
	b, err := read(path, MaxText)
	if err != nil {
		return Text{}, err
	}
	return NewText(b)
}

// Bytes returns a file to view.
func (*Mac) Bytes(path string) ([]byte, error) {
	b, err := read(path, MaxView)
	if err == nil && len(b) > MaxView {
		err = errors.New("this file is larger than 32 MB")
	}
	return b, err
}

// Save writes an edited file and returns its new version. Without a version, it
// makes a new file. The file stays the same one, with its owner and rights.
func (*Mac) Save(path, text, version string) (string, error) {
	path, err := full(path)
	if err != nil {
		return "", err
	}
	if len(text) > MaxText {
		return "", errors.New("this is larger than 1 MB")
	}
	if version == "" {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			return "", errors.New("there is a file with this name already")
		}
		if err != nil {
			return "", plain(err)
		}
		return Version([]byte(text)), write(f, text)
	}
	before, err := read(path, MaxText)
	if err != nil {
		return "", err
	}
	if Version(before) != version {
		return "", ErrChanged
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return "", plain(err)
	}
	if err := write(f, text); err != nil {
		// Such as a full disk: what was there fit before.
		os.WriteFile(path, before, 0o644)
		return "", err
	}
	return Version([]byte(text)), nil
}

// NewFolder makes a folder.
func (*Mac) NewFolder(path string) error {
	path, err := full(path)
	if err != nil {
		return err
	}
	err = os.Mkdir(path, 0o755)
	if errors.Is(err, os.ErrExist) {
		return ErrNameTaken
	}
	return plain(err)
}

// Rename gives a file or a folder another name in the same folder.
func (*Mac) Rename(path, name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	path, before, err := movable(path)
	if err != nil {
		return err
	}
	to := filepath.Join(filepath.Dir(path), name)
	// Another spelling, such as a capital letter, can be the same file.
	if there, err := os.Lstat(to); err == nil && !(strings.EqualFold(filepath.Base(path), name) && os.SameFile(before, there)) {
		return ErrNameTaken
	}
	return plain(os.Rename(path, to))
}

// ErrNameTaken is the answer if a new name is in use.
var ErrNameTaken = errors.New("there is something with this name already")

// CheckName reports whether a file can have this name.
func CheckName(name string) error {
	switch {
	case strings.TrimSpace(name) == "" || name == "." || name == "..":
		return errors.New("enter a name")
	case strings.ContainsAny(name, "/\x00") || filepath.Base(name) != name:
		return errors.New("a name cannot contain a slash")
	}
	return nil
}

// Delete moves a file or a folder to the trash.
func (*Mac) Delete(path string) error {
	path, _, err := movable(path)
	if err != nil {
		return err
	}
	return plain(trash(path))
}

// movable is the full path of something that may go away: not the home folder
// or one that it is in.
func movable(path string) (string, os.FileInfo, error) {
	if path == "" {
		return "", nil, errors.New("nothing was named")
	}
	path, err := full(path)
	if err != nil {
		return "", nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err
	}
	if home = filepath.Clean(home); home == path || strings.HasPrefix(home, strings.TrimSuffix(path, string(filepath.Separator))+string(filepath.Separator)) {
		return "", nil, errors.New("the home folder is in there")
	}
	info, err := os.Lstat(path)
	return path, info, plain(err)
}

func write(f *os.File, text string) error {
	_, err := f.WriteString(text)
	return plain(errors.Join(err, f.Close()))
}

// plain leaves out the call and the path, which the window shows anyway.
func plain(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrNotExist):
		return errors.New("it does not exist any more")
	case errors.Is(err, os.ErrPermission):
		return errors.New("macOS or its owner does not allow this")
	}
	var p *os.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	var l *os.LinkError
	if errors.As(err, &l) {
		return l.Err
	}
	return err
}
