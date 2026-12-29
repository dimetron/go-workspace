package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// give lets a command that has not started yet use two files, see watchFiles in
// cmd/go-workspace.
func give(cmd *exec.Cmd, a, b *os.File) error {
	for _, f := range []*os.File{a, b} {
		h := windows.Handle(f.Fd())
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return err
		}
		cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(h))
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("GO_WORKSPACE_WATCH=%d,%d", a.Fd(), b.Fd()))
	return nil
}

var compressedFileSize = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")

// Allocated returns the space that a file takes. Volumes have holes.
func Allocated(file string) int64 {
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return 0
	}
	const failed = 0xffffffff
	var high uint32
	low, _, err := compressedFileSize.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&high)))
	if uint32(low) == failed && err != windows.ERROR_SUCCESS {
		return 0
	}
	return int64(high)<<32 | int64(uint32(low))
}

// nextData finds the first piece of a file from an offset on that is not a
// hole. The error is io.EOF if there is none.
func nextData(f *os.File, at int64) (from, to int64, err error) {
	info, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	if at >= info.Size() {
		return 0, 0, io.EOF
	}
	type piece struct{ offset, length int64 }
	ask := piece{at, info.Size() - at}
	var found piece
	var n uint32
	err = windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_QUERY_ALLOCATED_RANGES, (*byte)(unsafe.Pointer(&ask)), uint32(unsafe.Sizeof(ask)),
		(*byte)(unsafe.Pointer(&found)), uint32(unsafe.Sizeof(found)), &n, nil)
	if err != nil && err != windows.ERROR_MORE_DATA { // there are more pieces
		return 0, 0, err
	}
	if n == 0 {
		return 0, 0, io.EOF
	}
	from = max(found.offset, at)
	return from, min(found.offset+found.length, info.Size()), nil
}

// cloneFile copies all but the holes: NTFS has no clones.
func cloneFile(from, to string) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, out.Close()); err != nil {
			os.Remove(to)
		}
	}()
	var n uint32
	if err := windows.DeviceIoControl(windows.Handle(out.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil); err != nil {
		return err
	}
	if err := out.Truncate(info.Size()); err != nil {
		return err
	}
	for at := int64(0); ; {
		from, to, err := nextData(in, at)
		if err == io.EOF {
			return out.Sync()
		}
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.NewOffsetWriter(out, from), io.NewSectionReader(in, from, to-from)); err != nil {
			return err
		}
		at = to
	}
}

// exchange swaps the names of two files or folders. Windows has no single step
// for it, so a failure undoes the ones before.
func exchange(a, b string) error {
	spare := a + ".swap"
	if err := os.Rename(a, spare); err != nil {
		return err
	}
	if err := os.Rename(b, a); err != nil {
		return errors.Join(err, os.Rename(spare, a))
	}
	if err := os.Rename(spare, b); err != nil {
		return errors.Join(err, os.Rename(a, b), os.Rename(spare, a))
	}
	return nil
}

// private returns the space that only this file takes. Nothing shares it.
func private(file string) int64 { return Allocated(file) }

// onDisk gives each file places of its own: there are no clones.
func onDisk(f *os.File, offset, size int64) (place, contiguous int64) {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil {
		return 0, 0
	}
	return int64(info.FileIndexLow&(1<<21-1))<<42 + offset, size
}

func portInUse(err error) bool    { return errors.Is(err, windows.WSAEADDRINUSE) }
func portReserved(err error) bool { return errors.Is(err, windows.WSAEACCES) }

// systemAgent is the SSH agent of Windows. 1Password takes its place.
const systemAgent = `\\.\pipe\openssh-ssh-agent`

var SshSettings = func(ctx context.Context) ([]byte, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(system, "OpenSSH", "ssh.exe"), "-G", "github.com")
	noWindow(cmd)
	return cmd.Output()
}

type pipeConn struct{ *os.File }

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

func (p pipeConn) LocalAddr() net.Addr  { return pipeAddr(p.Name()) }
func (p pipeConn) RemoteAddr() net.Addr { return pipeAddr(p.Name()) }

// dialAgent connects to an SSH agent, which here is a named pipe.
func dialAgent(socket string) (net.Conn, error) {
	socket = strings.ReplaceAll(socket, "/", `\`)
	if !strings.HasPrefix(socket, `\\.\pipe\`) {
		return net.Dial("unix", socket)
	}
	name, err := windows.UTF16PtrFromString(socket)
	if err != nil {
		return nil, err
	}
	// The other side must not act as this user.
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: socket, Err: err}
	}
	return pipeConn{os.NewFile(uintptr(h), socket)}, nil
}

var (
	hostForm  = regexp.MustCompile(`^([A-Za-z]):([\\/].*)?$`)
	guestForm = regexp.MustCompile(`^/([a-z])(/.*)?$`)
)

// GuestPath is a path of this PC as programs of a workspace write it: C:\Users
// is /c/Users. The list of shared folders has this form.
func GuestPath(name string) string {
	m := hostForm.FindStringSubmatch(name)
	if m == nil {
		return name
	}
	return path.Clean("/" + strings.ToLower(m[1]) + strings.ReplaceAll(m[2], `\`, "/"))
}

// HostPath is the opposite.
func HostPath(name string) string {
	m := guestForm.FindStringSubmatch(name)
	if m == nil {
		return name
	}
	return filepath.Clean(strings.ToUpper(m[1]) + `:\` + strings.TrimPrefix(m[2], "/"))
}

// needsServing says that a shared folder needs a program that serves it.
const needsServing = true

// framed says that terminals of the guest do not need one here.
const framed = true
