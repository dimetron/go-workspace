//go:build !linux

package wificli

import (
	"context"
	"errors"
	"io"

	"go-workspace/internal/usb"
)

func leaseEvent([]string, io.Writer) bool { return false }

func proxy(context.Context, []string, io.Writer) error {
	return errors.New("proxy works only inside the Linux guest")
}

func connect(context.Context, usb.ID, string, []string, io.Writer, io.Writer) error {
	return errors.New("connect works only inside the Linux guest: run `go-workspace shell`, then `wifi connect NAME`")
}

func phoneRoutes(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
	return errors.New("phone works only inside the Linux guest")
}
