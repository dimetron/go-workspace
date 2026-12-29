package main

import (
	"bytes"
	"testing"
)

func TestReadFrames(t *testing.T) {
	var keys bytes.Buffer
	var cols, rows uint16
	in := bytes.NewReader([]byte("\x00\x03\x00ls\x00\x05\x01\x00\x78\x00\x28\x00\x02\x00\r\x00\x01\x07"))
	err := readFrames(in, &keys, func(c, r uint16) { cols, rows = c, r })
	if keys.String() != "ls\r" || cols != 120 || rows != 40 || err == nil {
		t.Errorf("%q %d %d %v", keys.String(), cols, rows, err)
	}
}
