//go:build unix

package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// give lets a command that has not started yet use two files, see watchFiles in
// cmd/go-workspace.
func give(cmd *exec.Cmd, a, b *os.File) error {
	cmd.ExtraFiles = []*os.File{a, b}
	return nil
}

// Allocated returns the space that a file takes. Volumes have holes.
func Allocated(file string) int64 {
	var st unix.Stat_t
	if unix.Lstat(file, &st) != nil {
		return 0
	}
	return st.Blocks * 512
}

// nextData finds the first piece of a file from an offset on that is not a
// hole. The error is io.EOF if there is none.
func nextData(f *os.File, at int64) (from, to int64, err error) {
	from, err = unix.Seek(int(f.Fd()), at, seekData)
	if errors.Is(err, unix.ENXIO) {
		return 0, 0, io.EOF
	}
	if err == nil {
		to, err = unix.Seek(int(f.Fd()), from, seekHole)
	}
	return from, to, err
}

func portInUse(err error) bool    { return errors.Is(err, syscall.EADDRINUSE) }
func portReserved(err error) bool { return errors.Is(err, syscall.EACCES) }

func dialAgent(socket string) (net.Conn, error) {
	return net.DialTimeout("unix", socket, 5*time.Second)
}

var SshSettings = func(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "/usr/bin/ssh", "-G", "github.com").Output()
}

const systemAgent = "" // SSH_AUTH_SOCK has it

// HostPath is a shared path as programs of this computer write it, and GuestPath
// as programs of a workspace do. Here they are the same.
func HostPath(path string) string  { return path }
func GuestPath(path string) string { return path }

// needsServing says that a shared folder needs a program that serves it.
const needsServing = false

// framed says that terminals of the guest do not need one here.
const framed = false
