package natwatch

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSumOf(t *testing.T) {
	content := bytes.Repeat([]byte("go-workspace"), 200_000) // more than one read
	want := fmt.Sprintf("%x", sha256.Sum256(content))
	read := func(b []byte, at int64) (int, error) {
		return bytes.NewReader(content).ReadAt(b[:min(len(b), 70_000)], at)
	}
	if got, err := sumOf(read, int64(len(content))); got != want || err != nil {
		t.Errorf("%s %v", got, err)
	}
	if _, err := sumOf(read, int64(len(content))+1); !errors.Is(err, errChanged) {
		t.Errorf("a file that got shorter: %v", err)
	}
	broken := errors.New("broken")
	if _, err := sumOf(func([]byte, int64) (int, error) { return 0, broken }, 5); !errors.Is(err, broken) {
		t.Error(err)
	}
}

func TestHashOnce(t *testing.T) {
	e := &examiner{files: map[fileKey]*hashing{}, hashers: make(chan struct{}, maxHashing)}
	var reads atomic.Int32
	var all sync.WaitGroup
	for range 50 {
		all.Go(func() {
			if s, err := e.hash(fileKey{inode: 1}, func() (string, error) { reads.Add(1); return "x", nil }); s != "x" || err != nil {
				t.Error(s, err)
			}
		})
	}
	all.Wait()
	if reads.Load() != 1 {
		t.Errorf("read %d times", reads.Load())
	}
	fail := func() (string, error) { reads.Add(1); return "", errChanged }
	e.hash(fileKey{inode: 2}, fail)
	if _, err := e.hash(fileKey{inode: 2}, fail); err == nil || reads.Load() != 3 {
		t.Error("a failure must not be kept")
	}
}
