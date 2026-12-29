package guest

import (
	"errors"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const seekHole, seekData = unix.SEEK_HOLE, unix.SEEK_DATA

// cloneFile makes a copy that shares its data with the file where the file
// system can do that, such as btrfs and XFS. On others, such as ext4, it copies
// all but the holes.
func cloneFile(from, to string) (err error) {
	in, err := os.OpenFile(from, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, out.Close()); err != nil {
			os.Remove(to)
		}
	}()
	if unix.IoctlFileClone(int(out.Fd()), int(in.Fd())) == nil {
		return nil
	}
	if err := out.Truncate(info.Size()); err != nil {
		return err
	}
	for at := int64(0); ; {
		from, to, err := nextData(in, at)
		if err == io.EOF {
			return out.Sync() // only a hole is left
		}
		if err != nil {
			return err
		}
		at = to
		if _, err := in.Seek(from, io.SeekStart); err != nil {
			return err
		}
		if _, err := out.Seek(from, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(out, in, at-from); err != nil {
			return err
		}
	}
}

// exchange swaps the names of two files or folders in one step.
func exchange(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}

// private returns the space that only this file takes, as far as onDisk knows.
func private(file string) int64 { return Allocated(file) }

// onDisk asks where the data at an offset of a file is, and how much of it, at
// most size bytes, is there in one piece. See FS_IOC_FIEMAP. A file system that
// does not tell has no clones either, so each file gets places of its own.
func onDisk(f *os.File, offset, size int64) (place, contiguous int64) {
	const fiemap = 0xc020660b
	var arg struct {
		start, length                   uint64
		flags, mapped, count, reserved_ uint32
		extent                          struct {
			logical, physical, length uint64
			_                         [2]uint64
			flags                     uint32
			_                         [3]uint32
		}
	}
	arg.start, arg.length, arg.count = uint64(offset), uint64(size), 1
	_, _, failed := unix.Syscall(unix.SYS_IOCTL, f.Fd(), fiemap, uintptr(unsafe.Pointer(&arg)))
	if failed != 0 {
		var st unix.Stat_t
		if unix.Fstat(int(f.Fd()), &st) != nil {
			return 0, 0
		}
		return int64(st.Ino&(1<<21-1))<<42 + offset, size
	}
	const unknown = 0x2 // no place yet
	e := arg.extent
	if arg.mapped == 0 || e.flags&unknown != 0 || e.logical > uint64(offset) {
		return 0, 0
	}
	skip := uint64(offset) - e.logical
	return int64(e.physical + skip), min(int64(e.length-skip), size)
}
