package main

import "testing"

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
