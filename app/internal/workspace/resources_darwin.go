package workspace

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// processUse returns the processor time and the footprint of a process, -1 if
// it has ended.
func processUse(pid int32) (time.Duration, int64, error) {
	lib, err := libproc()
	if err != nil {
		return 0, 0, err
	}
	var ratio struct{ numer, denom uint32 }
	if lib.timebase(unsafe.Pointer(&ratio)) != 0 || ratio.denom == 0 {
		return 0, 0, errors.New("the clock of the Mac cannot be read")
	}
	var i processInfo
	if lib.rusage(pid, 0, unsafe.Pointer(&i)) != 0 {
		return 0, -1, nil
	}
	return time.Duration((i.user + i.system) * uint64(ratio.numer) / uint64(ratio.denom)), int64(i.footprint), nil
}

// processInfo is struct rusage_info_v0 of <sys/resource.h>.
type processInfo struct {
	uuid                                               [16]byte
	user, system, idleWakeups, wakeups, pageins, wired uint64
	resident, footprint, startedAt, exitedAt           uint64
}

// regionInfo is struct proc_regioninfo of <sys/proc_info.h>.
type regionInfo struct {
	_                   [4]uint32
	_                   uint64
	_                   [3]uint32
	resident, sharedNow uint32 // pages
	swapped, dirtied    uint32
	_                   [7]uint32
	address, size       uint64
}

var libproc = sync.OnceValues(func() (f struct {
	rusage   func(pid int32, flavor int32, info unsafe.Pointer) int32
	pidinfo  func(pid, flavor int32, arg uint64, info unsafe.Pointer, size int32) int32
	children func(pid int32, pids unsafe.Pointer, size int32) int32
	timebase func(ratio unsafe.Pointer) int32
	sysctl   func(name string, value, size, to unsafe.Pointer, n uintptr) int32
	mib      func(name unsafe.Pointer, n uint32, value, size, to unsafe.Pointer, m uintptr) int32
}, err error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
	if err != nil {
		return f, err
	}
	purego.RegisterLibFunc(&f.rusage, lib, "proc_pid_rusage")
	purego.RegisterLibFunc(&f.pidinfo, lib, "proc_pidinfo")
	purego.RegisterLibFunc(&f.children, lib, "proc_listchildpids")
	purego.RegisterLibFunc(&f.timebase, lib, "mach_timebase_info")
	purego.RegisterLibFunc(&f.sysctl, lib, "sysctlbyname")
	purego.RegisterLibFunc(&f.mib, lib, "sysctl")
	return f, nil
})

// regionMemory adds up the pages of a process that hold data of its own, in
// memory or compressed. It returns 0 when they cannot be read.
func regionMemory(pid int32) int64 {
	var pages int64
	eachRegion(pid, func(r *regionInfo) { pages += int64(r.dirtied) + int64(r.swapped) })
	return pages * int64(os.Getpagesize())
}

// eachRegion calls f for the regions of a process, and reports whether there
// were any that can be read.
func eachRegion(pid int32, f func(*regionInfo)) bool {
	lib, err := libproc()
	if err != nil {
		return false
	}
	const pidRegionInfo = 7
	var address uint64
	for {
		var r regionInfo
		if lib.pidinfo(pid, pidRegionInfo, address, unsafe.Pointer(&r), int32(unsafe.Sizeof(r))) <= 0 || r.address+r.size <= address {
			return address > 0
		}
		f(&r)
		address = r.address + r.size
	}
}

// largeMappings is where macOS puts mappings of 1 GB. The virtual Macs of GitHub
// put them lower, and there all memory counts as the rest.
const largeMappings = 0x70_0000_0000

// pagesOf splits the pages of a process into those of Linux programs and the
// rest. gvx maps the memory of the programs in pieces of 1 GB, which macOS puts
// above largeMappings, and so can the Go heap be. heap is an address in the
// latter; 0 leaves everything in rest.
func pagesOf(pid int32, heap uint64) (linux, rest pageUse, ok bool) {
	const heapReach = 64 << 30 // more than a heap takes
	page := int64(os.Getpagesize())
	ok = eachRegion(pid, func(r *regionInfo) {
		use := pageUse{int64(r.dirtied) * page, int64(r.swapped) * page}
		inHeap := r.address+heapReach > heap && r.address < heap+heapReach
		if heap != 0 && r.address >= largeMappings && !inHeap {
			linux.add(use)
		} else {
			rest.add(use)
		}
	})
	return linux, rest, ok
}

// children lists the processes that pid has started.
func children(pid int) ([]int32, error) {
	lib, err := libproc()
	if err != nil {
		return nil, err
	}
	pids := make([]int32, 1024)
	n := lib.children(int32(pid), unsafe.Pointer(&pids[0]), int32(len(pids)*4))
	return pids[:max(0, min(int(n), len(pids)))], nil
}

// arguments returns the command line of a process, or nil when it cannot be
// read (it has ended, or it belongs to somebody else).
func arguments(pid int32) []string {
	lib, err := libproc()
	if err != nil {
		return nil
	}
	const ctlKern, kernProcArgs2 = 1, 49
	mib := [3]int32{ctlKern, kernProcArgs2, pid}
	buf := make([]byte, 64<<10)
	size := uintptr(len(buf))
	if lib.mib(unsafe.Pointer(&mib[0]), 3, unsafe.Pointer(&buf[0]), unsafe.Pointer(&size), nil, 0) != 0 || size < 4 {
		return nil
	}
	return parseArguments(buf[:size])
}

// parseArguments reads the answer of KERN_PROCARGS2: the number of arguments,
// the path of the program, some zeros, then the arguments, each ended by a zero.
func parseArguments(b []byte) []string {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b))
	b = b[4:]
	i := bytes.IndexByte(b, 0) // the path of the program
	if i < 0 {
		return nil
	}
	b = bytes.TrimLeft(b[i:], "\x00")
	var args []string
	for len(args) < n && len(b) > 0 {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			i = len(b)
		}
		args = append(args, string(b[:i]))
		if i+1 > len(b) {
			break
		}
		b = b[i+1:]
	}
	return args
}

func macMemory() int64 {
	lib, err := libproc()
	if err != nil {
		return 0
	}
	var n int64
	size := unsafe.Sizeof(n)
	lib.sysctl("hw.memsize", unsafe.Pointer(&n), unsafe.Pointer(&size), nil, 0)
	return n
}
