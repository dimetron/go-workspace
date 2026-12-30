package workspace

import (
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	processMemory = kernel32.NewProc("K32GetProcessMemoryInfo")
	memoryStatus  = kernel32.NewProc("GlobalMemoryStatusEx")
)

// processUse returns the processor time and the memory of a process, -1 if it
// has ended.
func processUse(pid int32) (time.Duration, int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, -1, nil
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, -1, nil
	}
	ticks := func(t windows.Filetime) time.Duration { // of 100 ns
		return time.Duration(int64(t.HighDateTime)<<32|int64(t.LowDateTime)) * 100
	}
	var m struct { // PROCESS_MEMORY_COUNTERS
		size, faults                             uint32
		peakWorkingSet, workingSet               uintptr
		peakPaged, paged, peakNonPaged, nonPaged uintptr
		pagefile, peakPagefile                   uintptr
	}
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, err := processMemory.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.size)); ok == 0 {
		return 0, 0, err
	}
	return ticks(kernel) + ticks(user), int64(m.workingSet), nil
}

// regionMemory returns 0: what processUse tells is right already.
func regionMemory(int32) int64 { return 0 }

// pagesOf is for macOS only.
func pagesOf(int32, uint64) (linux, rest pageUse, ok bool) { return }

// children lists the processes that pid has started.
func children(pid int) ([]int32, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var pids []int32
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ParentProcessID == uint32(pid) && entry.ProcessID != uint32(pid) {
			pids = append(pids, int32(entry.ProcessID))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return pids, nil
}

func arguments(pid int32) []string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	buf := make([]uint64, 8<<10) // the text follows the header
	size := uint32(len(buf) * 8)
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &size) != nil {
		return nil
	}
	args, err := windows.DecomposeCommandLine((*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String())
	if err != nil {
		return nil
	}
	return args
}

func macMemory() int64 {
	var m struct { // MEMORYSTATUSEX
		size, load                                               uint32
		total, available, totalPage, availablePage, totalVirtual uint64
		availableVirtual, extended                               uint64
	}
	m.size = uint32(unsafe.Sizeof(m))
	memoryStatus.Call(uintptr(unsafe.Pointer(&m)))
	return int64(m.total)
}
