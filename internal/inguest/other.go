//go:build !linux

package inguest

import (
	"context"
	"io"
)

func proxy(context.Context, string, io.Writer) error { return errGuestOnly }

func phoneRoutes(context.Context, io.Reader, io.Writer) error { return errGuestOnly }
