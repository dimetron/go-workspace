package guest

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// noWindow keeps Windows from opening a console for each command of the app.
func noWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// console is a pseudo console: a terminal whose two ends are pipes.
type console struct {
	in, out *os.File
	process *os.Process
	ended   chan struct{}
	err     error // of the end

	mu     sync.Mutex
	handle windows.Handle // 0 when closed; with mu
}

// startTerminal starts cmd in a terminal of its own. The exec package cannot
// give a process a pseudo console, so this does what its Start does.
func startTerminal(cmd *exec.Cmd, cols, rows uint16) (terminal, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	theirIn, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer theirIn.Close()
	out, theirOut, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	defer theirOut.Close()
	t := &console{in: in, out: out, ended: make(chan struct{})}
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(size, windows.Handle(theirIn.Fd()), windows.Handle(theirOut.Fd()), 0, &t.handle); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	if err := t.start(cmd); err != nil {
		t.Close()
		out.Close()
		return nil, err
	}
	cmd.Process = t.process
	go func() {
		_, t.err = t.process.Wait()
		close(t.ended)
		t.hangUp() // only this ends the output
	}()
	return t, nil
}

func (t *console) start(cmd *exec.Cmd) error {
	list, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer list.Delete()
	// The value of this attribute is the handle itself, not a pointer to it.
	if err := list.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&t.handle)), unsafe.Sizeof(t.handle)); err != nil {
		return err
	}
	info := windows.StartupInfoEx{ProcThreadAttributeList: list.List()}
	info.Cb = uint32(unsafe.Sizeof(info))
	info.Flags = windows.STARTF_USESTDHANDLES // none, or it would get those of the app
	program, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if cmd.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return err
		}
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	for _, e := range env {
		if strings.ContainsRune(e, 0) {
			return errors.New("an environment variable has a null character")
		}
	}
	block := utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
	var process windows.ProcessInformation
	if err := windows.CreateProcess(program, line, nil, nil, false, windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&block[0], dir, &info.StartupInfo, &process); err != nil {
		return &os.PathError{Op: "start", Path: cmd.Path, Err: err}
	}
	windows.CloseHandle(process.Thread)
	defer windows.CloseHandle(process.Process)
	t.process, err = os.FindProcess(int(process.ProcessId)) // while our handle keeps the number in use
	return err
}

func (t *console) Read(b []byte) (int, error)  { return t.out.Read(b) }
func (t *console) Write(b []byte) (int, error) { return t.in.Write(b) }

func (t *console) Resize(cols, rows uint16) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(t.handle, windows.Coord{X: int16(cols), Y: int16(rows)})
}

func (t *console) hangUp() {
	t.mu.Lock()
	h := t.handle
	t.handle = 0
	t.mu.Unlock()
	if h != 0 {
		windows.ClosePseudoConsole(h) // waits until the output is read, so without the lock
	}
}

func (t *console) Close() error {
	go t.hangUp()
	return t.in.Close()
}

// Wait gives a program that was hung up on a moment, like exec.Cmd.WaitDelay.
func (t *console) Wait() error {
	select {
	case <-t.ended:
	case <-time.After(2 * time.Second):
		t.process.Kill()
		<-t.ended
	}
	t.out.Close()
	return t.err
}
