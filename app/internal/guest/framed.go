package guest

import (
	"encoding/binary"
	"io"
	"os/exec"
	"sync"
)

// framedTerminal is a terminal in the guest, reached over the pipes of the
// helper's attach command.
type framedTerminal struct {
	io.Reader
	in  io.WriteCloser
	cmd *exec.Cmd
	mu  sync.Mutex // one frame at a time
}

func startFramed(cmd *exec.Cmd, _, _ uint16) (terminal, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &framedTerminal{Reader: out, in: in, cmd: cmd}, nil
}

func (t *framedTerminal) send(kind byte, body []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(body)+1))
	_, err := t.in.Write(append(append(frame, kind), body...))
	return err
}

func (t *framedTerminal) Write(b []byte) (int, error) {
	const most = 32 << 10
	for sent := 0; sent < len(b); sent += most { // such as a long text that was pasted
		if err := t.send(0, b[sent:min(sent+most, len(b))]); err != nil {
			return sent, err
		}
	}
	return len(b), nil
}

func (t *framedTerminal) Resize(cols, rows uint16) error {
	return t.send(1, binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, cols), rows))
}

func (t *framedTerminal) Close() error { return t.in.Close() }
func (t *framedTerminal) Wait() error  { return t.cmd.Wait() }
