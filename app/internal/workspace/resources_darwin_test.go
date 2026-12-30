package workspace

import (
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestParseArguments(t *testing.T) {
	b := []byte{2, 0, 0, 0}
	b = append(b, "/bin/sh\x00\x00\x00sh\x00-c\x00PATH=/bin\x00"...)
	if got := parseArguments(b); !slices.Equal(got, []string{"sh", "-c"}) {
		t.Errorf("%q", got)
	}
}

// TestRegionMemory compares the count with memory of a known size.
func TestRegionMemory(t *testing.T) {
	if n := unsafe.Sizeof(regionInfo{}); n != 96 {
		t.Fatalf("struct proc_regioninfo has 96 bytes, not %d", n)
	}
	const size = 64 << 20
	before := regionMemory(int32(os.Getpid()))
	b, err := unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(b)
	untouched := regionMemory(int32(os.Getpid()))
	for i := 0; i < size; i += 4096 {
		b[i] = 1
	}
	after := regionMemory(int32(os.Getpid()))
	if before == 0 || untouched-before > size/4 || after-before < size || after-before > size*5/4 {
		t.Errorf("%d MB, untouched %d MB, used %d MB", before>>20, untouched>>20, after>>20)
	}
}

// TestPagesOf uses memory of this test as if it were that of Linux programs.
func TestPagesOf(t *testing.T) {
	const used = 32 << 20
	pid, object := int32(os.Getpid()), new([64]byte)
	heap := uint64(uintptr(unsafe.Pointer(object)))
	linux, rest, ok := pagesOf(pid, heap)
	b, err := unix.Mmap(-1, 0, 1<<30, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(b)
	if at := uintptr(unsafe.Pointer(&b[0])); at < largeMappings {
		t.Skipf("this Mac puts a large mapping at %#x, below %#x", at, uint64(largeMappings))
	}
	for i := 0; i < used; i += 4096 {
		b[i] = 1
	}
	linux2, rest2, _ := pagesOf(pid, heap)
	sum := func(p pageUse) int64 { return p.RAM + p.Compressed }
	if more := sum(linux2) - sum(linux); !ok || sum(rest) == 0 || more < used || more > used*5/4 || sum(rest2)-sum(rest) > used/4 {
		t.Errorf("%t: %+v %+v, then %+v %+v", ok, linux, rest, linux2, rest2)
	}
	if linux, all, _ := pagesOf(pid, 0); linux != (pageUse{}) || sum(all) < sum(linux2) {
		t.Errorf("without an address: %+v %+v", linux, all)
	}
	if _, _, ok := pagesOf(1<<30, 0); ok {
		t.Error("a process that does not exist has memory")
	}
	runtime.KeepAlive(object)
}

// TestMemoryOf keeps the footprint of small processes and the last count of a
// large one until it is due again.
func TestMemoryOf(t *testing.T) {
	m := &meter{real: map[int32]realMemory{7: {300 << 20, time.Now()}, 8: {900 << 20, time.Now()}}}
	for _, c := range []struct {
		pid             int32
		footprint, want int64
	}{{7, 600 << 20, 300 << 20}, {8, 500 << 20, 500 << 20}, {7, 40 << 20, 40 << 20}} {
		if got := m.memoryOf(c.pid, c.footprint); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
	if _, kept := m.real[7]; kept {
		t.Error("the count of a process that became small is kept")
	}
}
