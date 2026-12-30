package inguest

import (
	"context"
	"net"
	"os"

	"go-workspace/internal/sshagent"
)

// agent offers the Mac's SSH agent on a Unix socket. The app is at the other
// end of standard input and output.
func agent(ctx context.Context, socket string) error {
	os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		os.Stdin.Close()
	}()
	return sshagent.Listen(l, os.Stdin, os.Stdout)
}
