package usbfs

import "testing"

func TestRoundTrip(t *testing.T) {
	c, c2 := Control{0xc0, 5, 0xfc, 1, 4, 1000, 0x1122334455667788}, Control{}
	if c2.Unmarshal(c.Marshal()); c != c2 {
		t.Errorf("%+v != %+v", c, c2)
	}
	b, b2 := Bulk{0x84, 32768, 100, 0x1122334455667788}, Bulk{}
	if b2.Unmarshal(b.Marshal()); b != b2 {
		t.Errorf("%+v != %+v", b, b2)
	}
}

func TestNumbers(t *testing.T) {
	if Minor(1, 2) != 1 || Minor(2, 1) != 128 || DevPath(1, 2) != "bus/usb/001/002" {
		t.Error("wrong device numbering")
	}
}
