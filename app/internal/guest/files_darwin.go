package guest

import (
	"os"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const seekHole, seekData = 3, 4 // lseek(2)

// cloneFile makes a copy that shares its data with the file.
func cloneFile(from, to string) error { return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW) }

// exchange swaps the names of two files or folders in one step.
func exchange(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }

// private asks APFS for ATTR_CMNEXT_PRIVATESIZE, see getattrlist(2).
func private(file string) int64 {
	list := struct {
		count, reserved                  uint16
		common, volume, dir, file, extra uint32
	}{count: 5, extra: 0x8}
	var answer struct {
		length uint32
		size   [2]uint32
	}
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
	if err != nil {
		return Allocated(file)
	}
	var getattrlist func(path string, list, answer unsafe.Pointer, size uintptr, options uint64) int32
	purego.RegisterLibFunc(&getattrlist, lib, "getattrlist")
	const noFollow, extended = 0x1, 0x20
	if getattrlist(file, unsafe.Pointer(&list), unsafe.Pointer(&answer), unsafe.Sizeof(answer), noFollow|extended) != 0 || answer.length != uint32(unsafe.Sizeof(answer)) {
		return Allocated(file)
	}
	return int64(answer.size[0]) | int64(answer.size[1])<<32
}

// onDisk asks where the data at an offset of a file is, and how much of it, at
// most size bytes, is there in one piece. See F_LOG2PHYS_EXT in fcntl(2).
func onDisk(f *os.File, offset, size int64) (place, contiguous int64) {
	// struct log2phys has no padding, so its numbers are not aligned. The rest
	// is there because Go passes a pointer to a Flock_t, which is larger.
	var arg struct {
		flags uint32
		size  [2]uint32
		place [2]uint32
		spare [3]uint32
	}
	split := func(n int64) [2]uint32 { return [2]uint32{uint32(n), uint32(n >> 32)} }
	join := func(n [2]uint32) int64 { return int64(n[0]) | int64(n[1])<<32 }
	arg.size, arg.place = split(size), split(offset)
	if unix.FcntlFlock(f.Fd(), unix.F_LOG2PHYS_EXT, (*unix.Flock_t)(unsafe.Pointer(&arg))) != nil {
		return 0, 0
	}
	return join(arg.place), min(join(arg.size), size)
}
