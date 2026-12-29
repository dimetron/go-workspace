//go:build windows

// The installer of go-workspace for Windows. The files are a zip at the end of
// this program. The same program without them is uninstall.exe. Both work for
// one user, so Windows does not ask for an administrator.
package main

import (
	"archive/zip"
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	name      = "go-workspace"
	uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + name
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		var files *zip.ReadCloser
		if files, err = zip.OpenReader(exe); err == nil {
			err = install(&files.Reader)
		} else if errors.Is(err, zip.ErrFormat) {
			err = remove(filepath.Dir(exe))
		}
	}
	if err != nil {
		fmt.Println("\nThis did not work:", err)
		wait("Press Enter to close this window.")
		os.Exit(1)
	}
}

func wait(why string) {
	fmt.Print("\n", why, " ")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func quiet() bool { return len(os.Args) > 1 && strings.EqualFold(os.Args[1], "/quiet") }

func install(files *zip.Reader) error {
	fmt.Println("Installing go-workspace. Your workspaces stay as they are.")
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", name)
	if !filepath.IsAbs(dir) {
		return errors.New("Windows does not say where programs of this user are")
	}
	fresh, old := dir+".new", dir+".old"
	for _, d := range []string{fresh, old} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	if err := unpack(files, fresh); err != nil {
		os.RemoveAll(fresh)
		return err
	}
	for {
		err := os.Rename(dir, old) // fails while a program in there runs
		if err == nil || errors.Is(err, os.ErrNotExist) {
			break
		}
		if quiet() {
			os.RemoveAll(fresh)
			return errors.New("go-workspace is open")
		}
		wait("go-workspace is open. Quit it, also next to the clock, then press Enter.")
	}
	if err := os.Rename(fresh, dir); err != nil {
		os.Rename(old, dir)
		return err
	}
	os.RemoveAll(old)
	if err := register(dir); err != nil {
		return err
	}
	fmt.Println("\nDone. go-workspace is in the Start menu.")
	if quiet() {
		return nil
	}
	cmd := exec.Command(filepath.Join(dir, name+".exe"))
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return err
	}
	time.Sleep(2 * time.Second) // to read the line above
	return nil
}

func unpack(files *zip.Reader, dir string) error {
	var all, done uint64
	for _, f := range files.File {
		all += f.UncompressedSize64
	}
	for _, f := range files.File {
		rel, ok := strings.CutPrefix(f.Name, name+"/")
		if rel == "" || f.FileInfo().IsDir() {
			continue
		}
		if !ok || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return fmt.Errorf("unexpected file %q", f.Name)
		}
		to := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := write(f, to, func(n int) {
			done += uint64(n)
			fmt.Printf("\r  %3d%%", done*100/max(all, 1))
		}); err != nil {
			return err
		}
	}
	return nil
}

func write(f *zip.File, to string, wrote func(int)) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	buf := make([]byte, 4<<20)
	for err == nil {
		var n int
		n, err = io.ReadFull(in, buf)
		if _, werr := out.Write(buf[:n]); werr != nil {
			err = werr
		}
		wrote(n)
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF { // the zip has checked it at its end
		err = nil
	}
	return errors.Join(err, out.Close())
}

func shortcut() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, name+".lnk")
}

func register(dir string) error {
	exe := filepath.Join(dir, name+".exe")
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	script := fmt.Sprintf("$s = (New-Object -ComObject WScript.Shell).CreateShortcut(%s); $s.TargetPath = %s; $s.WorkingDirectory = %s; $s.Save()", q(shortcut()), q(exe), q(dir))
	if out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput(); err != nil {
		return fmt.Errorf("the entry in the Start menu: %w %s", err, out)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstall, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return errors.Join(k.SetStringValue("DisplayName", name), k.SetStringValue("DisplayIcon", exe), k.SetStringValue("InstallLocation", dir),
		k.SetStringValue("Publisher", name), k.SetStringValue("UninstallString", `"`+filepath.Join(dir, "uninstall.exe")+`"`),
		k.SetDWordValue("NoModify", 1), k.SetDWordValue("NoRepair", 1), k.SetDWordValue("EstimatedSize", 500<<10))
}

// remove deletes only what install made, never another folder that somebody
// copied this program to.
func remove(dir string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstall, registry.QUERY_VALUE)
	if err != nil {
		return errors.New("go-workspace is not installed: this program is only its uninstaller")
	}
	installed, _, err := k.GetStringValue("InstallLocation")
	k.Close()
	if err != nil || !strings.EqualFold(filepath.Clean(installed), filepath.Clean(dir)) || !strings.EqualFold(filepath.Base(dir), name) {
		return errors.New("go-workspace is installed in another folder: " + installed)
	}
	if !quiet() {
		wait("Press Enter to remove go-workspace. Your workspaces stay. Close this window to keep it.")
	}
	if err := os.Remove(filepath.Join(dir, name+".exe")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("go-workspace is open: quit it first")
	}
	os.Remove(shortcut())
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstall); err != nil {
		return err
	}
	// This program is in the folder, so another one deletes it a moment later.
	cmd := exec.Command("cmd.exe")
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, CmdLine: `cmd.exe /d /c ping -n 3 127.0.0.1 >nul & rmdir /s /q "` + dir + `"`}
	return cmd.Start()
}
