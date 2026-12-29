package wificli

import (
	"context"
	"net"
	"os"

	"go-workspace/internal/sshagent"
)

// agent offers the Mac's SSH agent on a Unix socket. The app is at the other
// end of standard input and output.
func agent(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	os.Remove(args[0])
	l, err := net.Listen("unix", args[0])
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(args[0], 0o600); err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		os.Stdin.Close()
	}()
	return sshagent.Listen(l, os.Stdin, os.Stdout)
}
