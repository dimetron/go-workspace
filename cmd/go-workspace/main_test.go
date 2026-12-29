package main

import (
	"testing"

	"go-workspace/internal/usb"
)

func TestParseID(t *testing.T) {
	for s, want := range map[string]usb.ID{
		"2357:012d":              {Vendor: 0x2357, Product: 0x012d},
		"0x2357:0x012D@08320000": {Vendor: 0x2357, Product: 0x012d, Location: 0x08320000},
	} {
		if got, err := parseID(s); err != nil || got != want {
			t.Errorf("%s: %+v %v", s, got, err)
		}
	}
	for _, s := range []string{"", "2357", "2357:", "12357:1", "2357:012d@", "x:y"} {
		if id, err := parseID(s); err == nil {
			t.Errorf("%q accepted as %+v", s, id)
		}
	}
}

func TestParseSubnets(t *testing.T) {
	got, err := parseSubnets("192.168.8.0/24, 10.1.2.3")
	if err != nil || len(got) != 2 || got[0].String() != "192.168.8.0/24" || got[1].String() != "10.1.2.3/32" {
		t.Errorf("%v %v", got, err)
	}
	for _, s := range []string{"", "lan", "192.168.8.1/24", "8.8.8.0/24", "10.0.0.0/8", "10.0.2.0/24"} {
		if got, err := parseSubnets(s); err == nil {
			t.Errorf("%q accepted as %v", s, got)
		}
	}
}
