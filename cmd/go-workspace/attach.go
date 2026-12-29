package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"z.gfire.dev/gvx/pkg/gvx/control"
)

// attach runs a command in a terminal of the guest, for the app on Windows. A
// console of Windows in between, as `exec -t` needs one, draws everything anew
// and drops what it does not know. Here the output is just that of the program.
// Input comes in frames: two bytes with the length of the rest, a type (0 for
// keys, 1 for a new size), and the data.
func attach(args []string) int {
	if err := attachTo(args); err != nil {
		fmt.Fprintln(os.Stderr, "go-workspace:", err)
		return 1
	}
	return 0
}

func attachTo(args []string) error {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	socket := fs.String("S", "", "")
	dir := fs.String("w", "", "")
	var env []string
	fs.Func("e", "", func(v string) error { env = append(env, v); return nil })
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := control.Dial(ctx, control.DialOptions{Endpoint: *socket, ClientName: "go-workspace", HandshakeTimeout: 10 * time.Second})
	if err != nil {
		return err
	}
	defer client.Close()
	stream, err := client.OpenStream(ctx, control.MethodExecStart, control.ExecStartRequest{
		Argv: fs.Args(), Env: env, WorkDir: *dir, Stdin: true, TTY: true, Rows: 24, Cols: 80,
	})
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := stream.WaitResponse(ctx, &control.ExecStartResponse{}); err != nil {
		return err
	}
	go func() {
		readFrames(os.Stdin, stream.ChannelWriter(ctx, control.ChannelStdin, false), func(cols, rows uint16) {
			stream.SendEvent(ctx, "exec.resize", control.ExecResizeEvent{Rows: rows, Cols: cols})
		})
		cancel() // the window has closed the terminal
	}()
	shown := make(chan struct{})
	go func() {
		io.Copy(os.Stdout, stream.ChannelReader(ctx, control.ChannelStdout))
		close(shown)
	}()
	for {
		e, err := stream.RecvEvent(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Type != "exec.exit" {
			continue
		}
		select { // a program in the background can keep the terminal
		case <-shown:
		case <-time.After(time.Second):
		}
		var exit control.ExecExitEvent
		return json.Unmarshal(e.Data, &exit)
	}
}

func readFrames(r io.Reader, keys io.Writer, resize func(cols, rows uint16)) error {
	head := make([]byte, 2)
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return err
		}
		frame := make([]byte, binary.BigEndian.Uint16(head))
		if _, err := io.ReadFull(r, frame); err != nil {
			return err
		}
		switch {
		case len(frame) > 0 && frame[0] == 0:
			if _, err := keys.Write(frame[1:]); err != nil {
				return err
			}
		case len(frame) == 5 && frame[0] == 1:
			resize(binary.BigEndian.Uint16(frame[1:]), binary.BigEndian.Uint16(frame[3:]))
		default:
			return errors.New("unknown frame")
		}
	}
}
