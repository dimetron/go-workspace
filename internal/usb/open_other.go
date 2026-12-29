//go:build !linux && !(darwin && arm64)

package usb

import "errors"

// Open needs a driver interface that exists for macOS and Linux only.
func Open(ID) (Device, error) {
	return nil, errors.New("usb: device not found: the WiFi adapter works on a Mac only")
}
