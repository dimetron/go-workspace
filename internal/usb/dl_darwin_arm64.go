package usb

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// This file is a minimal C function caller that works with CGO_ENABLED=0. It
// resolves symbols with dlsym and calls them through the runtime's libc call
// path, the same technique gvx uses for Hypervisor.framework.

//go:cgo_import_dynamic libc_dlopen dlopen "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_dlsym dlsym "/usr/lib/libSystem.B.dylib"

func dlopenTrampoline()
func dlsymTrampoline()
func addrOfDlopen() uintptr
func addrOfDlsym() uintptr

//go:linkname syscall9 syscall.syscall9
func syscall9(fn, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) (r1, r2 uintptr, err syscall.Errno)

// ccall calls a C function with up to nine integer or pointer arguments. The
// directive makes every pointer converted in the argument list escape to the
// heap and stay alive for the call, so C never sees a moving stack address.
//
//go:uintptrescapes
func ccall(fn uintptr, args ...uintptr) uintptr {
	var a [9]uintptr
	if copy(a[:], args) < len(args) {
		panic("usb: too many C arguments")
	}
	r, _, _ := syscall9(fn, a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7], a[8])
	return r
}

func cstr(s string) unsafe.Pointer { return unsafe.Pointer(&append([]byte(s), 0)[0]) }

// api holds the resolved IOKit and CoreFoundation entry points.
type api struct {
	IOServiceMatching, IOServiceGetMatchingServices, IOIteratorNext, IOObjectRelease,
	IORegistryEntryCreateCFProperty, IOCreatePlugInInterfaceForService, IODestroyPlugInInterface,
	CFStringCreateWithCString, CFNumberGetValue, CFUUIDCreateFromUUIDBytes, CFRelease,
	pthread_sigmask uintptr
}

var loadAPI = sync.OnceValues(func() (*api, error) {
	var a api
	for _, lib := range []struct {
		path string
		syms map[string]*uintptr
	}{
		{"/usr/lib/libSystem.B.dylib", map[string]*uintptr{"pthread_sigmask": &a.pthread_sigmask}},
		{"/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", map[string]*uintptr{
			"CFStringCreateWithCString": &a.CFStringCreateWithCString,
			"CFNumberGetValue":          &a.CFNumberGetValue,
			"CFUUIDCreateFromUUIDBytes": &a.CFUUIDCreateFromUUIDBytes,
			"CFRelease":                 &a.CFRelease,
		}},
		{"/System/Library/Frameworks/IOKit.framework/IOKit", map[string]*uintptr{
			"IOServiceMatching":                 &a.IOServiceMatching,
			"IOServiceGetMatchingServices":      &a.IOServiceGetMatchingServices,
			"IOIteratorNext":                    &a.IOIteratorNext,
			"IOObjectRelease":                   &a.IOObjectRelease,
			"IORegistryEntryCreateCFProperty":   &a.IORegistryEntryCreateCFProperty,
			"IOCreatePlugInInterfaceForService": &a.IOCreatePlugInInterfaceForService,
			"IODestroyPlugInInterface":          &a.IODestroyPlugInInterface,
		}},
	} {
		h := ccall(addrOfDlopen(), uintptr(cstr(lib.path)), 2 /* RTLD_NOW */)
		if h == 0 {
			return nil, fmt.Errorf("usb: cannot load %s", lib.path)
		}
		for name, dst := range lib.syms {
			if *dst = ccall(addrOfDlsym(), h, uintptr(cstr(name))); *dst == 0 {
				return nil, fmt.Errorf("usb: symbol %s not found", name)
			}
		}
	}
	return &a, nil
})
