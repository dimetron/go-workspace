// Package sshagent lends an SSH agent to a guest over a pair of pipes. Private
// keys stay in the agent. The guest can list the keys and ask for signatures,
// and nothing else: it cannot add, delete or lock keys.
package sshagent

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// A frame is the number of a connection, the length of a message, and the
// message as in the agent protocol. Length 0 ends the connection.

const (
	maxMessage     = 256 << 10 // the limit of OpenSSH
	maxConnections = 32

	failure       = 5
	listRequest   = 11
	listAnswer    = 12
	signRequest   = 13
	extendRequest = 27
)

var errTooLong = errors.New("sshagent: message too long")

type frames struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *frames) send(id uint32, message []byte) error {
	b := binary.BigEndian.AppendUint32(nil, id)
	b = binary.BigEndian.AppendUint32(b, uint32(len(message)))
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.w.Write(append(b, message...))
	return err
}

func readMessage(r io.Reader) ([]byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(n[:])
	if size > maxMessage {
		return nil, errTooLong
	}
	b := make([]byte, size)
	_, err := io.ReadFull(r, b)
	return b, err
}

func readFrame(r io.Reader) (uint32, []byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return 0, nil, err
	}
	b, err := readMessage(r)
	return binary.BigEndian.Uint32(n[:]), b, err
}

func writeMessage(w io.Writer, message []byte) error {
	_, err := w.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(message))), message...))
	return err
}

// Listen is the end in the guest. It passes what programs ask on l to out, and
// the answers from in back to them, until in ends.
func Listen(l net.Listener, in io.Reader, out io.Writer) error {
	f := &frames{w: out}
	var mu sync.Mutex
	open := map[uint32]net.Conn{}
	go func() {
		for id := uint32(1); ; id++ {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			full := len(open) >= maxConnections
			if !full {
				open[id] = c
			}
			mu.Unlock()
			if full {
				c.Close()
				continue
			}
			go func() {
				for {
					m, err := readMessage(c)
					if err != nil || len(m) == 0 || f.send(id, m) != nil {
						break
					}
				}
				c.Close()
				mu.Lock()
				delete(open, id)
				mu.Unlock()
				f.send(id, nil)
			}()
		}
	}()
	defer func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range open {
			c.Close()
		}
	}()
	for {
		id, m, err := readFrame(in)
		if err != nil {
			return err
		}
		mu.Lock()
		c := open[id]
		mu.Unlock()
		if c == nil {
			continue
		}
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if len(m) == 0 || writeMessage(c, m) != nil {
			c.Close()
		}
	}
}

// Relay is the end on the Mac. It asks the agent that dial connects to. It
// does not trust the guest. It returns when in ends.
func Relay(in io.Reader, out io.Writer, dial func() (net.Conn, error)) error {
	f := &frames{w: out}
	open := map[uint32]chan []byte{}
	var agents sync.WaitGroup
	done := make(chan struct{})
	defer func() {
		close(done)
		for _, c := range open {
			close(c)
		}
		agents.Wait()
	}()
	for {
		id, m, err := readFrame(in)
		if err != nil {
			return err
		}
		c := open[id]
		if len(m) == 0 {
			if c != nil {
				close(c)
				delete(open, id)
			}
			continue
		}
		if c == nil {
			if len(open) >= maxConnections {
				f.send(id, nil)
				continue
			}
			c = make(chan []byte, 4)
			open[id] = c
			agents.Add(1)
			go func() {
				defer agents.Done()
				serve(c, done, dial, func(answer []byte) { f.send(id, answer) })
			}()
		}
		select {
		case c <- m:
		default: // a well-behaved program waits for each answer
			close(c)
			delete(open, id)
			f.send(id, nil)
		}
	}
}

func serve(requests <-chan []byte, done <-chan struct{}, dial func() (net.Conn, error), answer func([]byte)) {
	var agent net.Conn
	ended := make(chan struct{})
	defer close(ended)
	for m := range requests {
		if t := m[0]; t != listRequest && t != signRequest && t != extendRequest {
			answer([]byte{failure})
			continue
		}
		if agent == nil {
			c, err := dial()
			if err != nil {
				answer([]byte{failure})
				continue
			}
			agent = c
			defer c.Close()
			go func() { // do not wait for somebody to approve a request of a guest that is gone
				select {
				case <-done:
					c.Close()
				case <-ended:
				}
			}()
		}
		reply, err := ask(agent, m)
		if err != nil || len(reply) == 0 {
			agent.Close()
			agent = nil
			reply = []byte{failure}
		}
		answer(reply)
	}
}

func ask(agent net.Conn, message []byte) ([]byte, error) {
	if err := writeMessage(agent, message); err != nil {
		return nil, err
	}
	return readMessage(agent)
}

// Keys returns the comments of the keys that an agent offers.
func Keys(agent net.Conn) ([]string, error) {
	b, err := ask(agent, []byte{listRequest})
	if err != nil {
		return nil, err
	}
	bad := errors.New("the SSH agent did not list its keys")
	if len(b) < 5 || b[0] != listAnswer {
		return nil, bad
	}
	n := binary.BigEndian.Uint32(b[1:])
	b = b[5:]
	next := func() (s string, ok bool) {
		if len(b) < 4 {
			return "", false
		}
		size := binary.BigEndian.Uint32(b)
		if uint64(size) > uint64(len(b)-4) {
			return "", false
		}
		s, b = string(b[4:4+size]), b[4+size:]
		return s, true
	}
	keys := []string{}
	for range n {
		if _, ok := next(); !ok {
			return nil, bad
		}
		comment, ok := next()
		if !ok {
			return nil, bad
		}
		keys = append(keys, comment)
	}
	return keys, nil
}
