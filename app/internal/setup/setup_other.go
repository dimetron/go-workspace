//go:build !windows

package setup

import "errors"

const hasChoice = false

var errNothing = errors.New("this system needs nothing")

func step() string   { return "" }
func enable() error  { return errNothing }
func restart() error { return errNothing }
