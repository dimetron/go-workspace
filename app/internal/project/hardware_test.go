package project

import (
	"context"
	"io"
)

// typist is a terminal in which someone types a script.
type typist struct {
	ctx context.Context
	in  chan []byte
	out chan []byte
}

func (c *typist) Context() context.Context { return c.ctx }

func (c *typist) Send(b []byte) error { c.out <- b; return nil }

func (c *typist) Receive() ([]byte, error) {
	select {
	case b := <-c.in:
		return b, nil
	case <-c.ctx.Done():
		return nil, io.EOF
	}
}
