package guest

import (
	"os/exec"
	"testing"
)

func TestDNSEvent(t *testing.T) {
	if _, told := dnsChanged(); !told {
		t.Error("macOS does not tell of changes")
	}
	// Only the system may post the real event, so this is one of our own.
	const event = "com.go-workspace.test"
	posted := notifyCheck(event)
	if posted == nil {
		t.Fatal("no events")
	}
	posted() // the first one is always true
	if posted() {
		t.Error("an event that nobody posted")
	}
	if out, err := exec.Command("/usr/bin/notifyutil", "-p", event).CombinedOutput(); err != nil {
		t.Skip(err, string(out))
	}
	if !posted() {
		t.Error("the event was not seen")
	}
	if posted() {
		t.Error("one event was seen twice")
	}
}
