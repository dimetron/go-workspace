package macshell

import (
	"bytes"
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var procPidInfo = sync.OnceValues(func() (f func(pid, flavor int32, arg uint64, buffer unsafe.Pointer, size int32) int32, err error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err == nil {
		purego.RegisterLibFunc(&f, lib, "proc_pidinfo")
	}
	return f, err
})

// folderOf asks the kernel. See struct proc_vnodepathinfo in sys/proc_info.h:
// two times 152 bytes about a folder and its path; the first is the current one.
func folderOf(pid int) (string, error) {
	const vnodePathInfo, about, path = 9, 152, 1024
	info, err := procPidInfo()
	if err != nil {
		return "", err
	}
	buf := make([]byte, 2*(about+path))
	if n := info(int32(pid), vnodePathInfo, 0, unsafe.Pointer(&buf[0]), int32(len(buf))); int(n) != len(buf) {
		return "", errors.New("the folder of this terminal is not known")
	}
	name, _, _ := bytes.Cut(buf[about:about+path], []byte{0})
	if len(name) == 0 {
		return "", errors.New("the folder of this terminal is not known")
	}
	return string(name), nil
}
