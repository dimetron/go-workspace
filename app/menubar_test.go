package main

import (
	"testing"

	"go-workspace/app/internal/guest"
)

func TestMenuTitle(t *testing.T) {
	for want, got := range map[string]string{
		"Main: stopped":            menuTitle("Main", guest.Status{State: "stopped"}, guest.WiFi{State: "connected", SSID: "x"}),
		"Main: running, WiFi cafe": menuTitle("Main", guest.Status{State: "running"}, guest.WiFi{State: "connected", SSID: "cafe"}),
		"Main: running":            menuTitle("Main", guest.Status{State: "running"}, guest.WiFi{State: "joining", SSID: "cafe"}),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
