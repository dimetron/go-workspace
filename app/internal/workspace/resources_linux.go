package workspace

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// processUse returns the processor time and the memory of a process, -1 if it
// has ended. Pages that several processes share count in parts: the programs of
// a workspace are processes of their own that share its memory.
func processUse(pid int32) (time.Duration, int64, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, -1, nil
	}
	// The name, in brackets, can have spaces and brackets.
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 22 {
		return 0, -1, nil
	}
	user, _ := strconv.ParseInt(f[11], 10, 64)
	system, _ := strconv.ParseInt(f[12], 10, 64)
	const tick = time.Second / 100 // the same on every architecture of ours
	busy := time.Duration(user+system) * tick
	if n := field(fmt.Sprintf("/proc/%d/smaps_rollup", pid), "Pss:"); n > 0 {
		return busy, n + field(fmt.Sprintf("/proc/%d/smaps_rollup", pid), "SwapPss:"), nil
	}
	pages, _ := strconv.ParseInt(f[21], 10, 64)
	return busy, pages * int64(os.Getpagesize()), nil
}

// field reads a number in kB from a file of /proc.
func field(file, name string) int64 {
	b, _ := os.ReadFile(file)
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == name {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return 0
}

// regionMemory returns 0: what processUse tells is right already.
func regionMemory(int32) int64 { return 0 }

// pagesOf is for macOS only.
func pagesOf(int32, uint64) (linux, rest pageUse, ok bool) { return }

// children lists the processes that pid has started.
func children(pid int) ([]int32, error) {
	tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil {
		return nil, nil // it has ended
	}
	var pids []int32
	for _, t := range tasks {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/children", pid, t.Name()))
		for _, f := range strings.Fields(string(b)) {
			if n, err := strconv.ParseInt(f, 10, 32); err == nil {
				pids = append(pids, int32(n))
			}
		}
	}
	return pids, nil
}

func arguments(pid int32) []string {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func macMemory() int64 { return field("/proc/meminfo", "MemTotal:") }
