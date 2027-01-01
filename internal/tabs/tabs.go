// Package tabs lets programs in a guest use browser tabs of the app, over a pair
// of pipes. The guest asks, and the app decides what it answers.
package tabs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// Socket is where programs in the guest ask.
const Socket = "/run/browser-tabs.sock"

const (
	maxAsked   = 8 << 10  // from a program
	maxRequest = 64 << 10 // to the app: JSON can make six bytes of one
	maxAtOnce  = 8
)

// What a request can ask for.
const (
	Open  = "open"  // a new tab with Address
	Go    = "go"    // to Address in the tab ID
	Text  = "text"  // what the page of the tab ID says
	HTML  = "html"  // the page of the tab ID as it is now
	List  = "list"  // the tabs
	Close = "close" // the tab ID
)

type Request struct {
	Do      string `json:"do"`
	ID      int    `json:"id,omitempty"`
	Address string `json:"address,omitempty"`
	Project string `json:"project,omitempty"` // whose tabs the new one is among
}

// Tab is one tab that a program in the workspace opened.
type Tab struct {
	ID    int    `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// Answer can have both tabs and an error, such as a new tab whose page did not load.
type Answer struct {
	Tabs  []Tab  `json:"tabs,omitempty"`
	Text  string `json:"text,omitempty"`
	Cut   bool   `json:"cut,omitempty"` // the page is longer than Text
	Error string `json:"error,omitempty"`
}

// Both directions have one JSON value on each line, with the number of the request.
type numberedRequest struct {
	N uint64 `json:"n"`
	Request
}

type numberedAnswer struct {
	N uint64 `json:"n"`
	Answer
}

// Ask sends one request to the socket of Serve.
func Ask(ctx context.Context, socket string, r Request) (a Answer, err error) {
	b, err := json.Marshal(r)
	if err != nil {
		return a, err
	}
	if len(b) >= maxAsked {
		return a, errors.New("this address is too long")
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return a, errors.New("no window offers browser tabs to this workspace")
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if _, err = c.Write(append(b, '\n')); err == nil {
		err = json.NewDecoder(c).Decode(&a)
	}
	switch {
	case ctx.Err() != nil:
		return a, ctx.Err()
	case err != nil:
		return a, errors.New("the app gave no answer")
	case a.Error != "":
		return a, errors.New(a.Error)
	}
	return a, nil
}

// Serve is the end in the guest. It passes what programs ask on l to out, and the
// answers from in back to them, until in ends.
func Serve(l net.Listener, in io.Reader, out io.Writer) error {
	var mu sync.Mutex // for waiting, last and send
	waiting := map[uint64]chan Answer{}
	last := uint64(0)
	send := json.NewEncoder(out)
	done := make(chan struct{})
	defer close(done)
	defer l.Close()
	ask := func(c net.Conn) {
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		var r Request
		if json.NewDecoder(io.LimitReader(c, maxAsked)).Decode(&r) != nil {
			return
		}
		answer := make(chan Answer, 1)
		mu.Lock()
		last++
		n := last
		waiting[n] = answer
		err := send.Encode(numberedRequest{n, r})
		mu.Unlock()
		if err != nil {
			return
		}
		select {
		case a := <-answer:
			c.SetDeadline(time.Now().Add(time.Minute))
			json.NewEncoder(c).Encode(a)
		case <-done:
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go ask(c)
		}
	}()
	answers := json.NewDecoder(in)
	for {
		var a numberedAnswer
		if err := answers.Decode(&a); err != nil {
			return err
		}
		mu.Lock()
		if c := waiting[a.N]; c != nil {
			c <- a.Answer
			delete(waiting, a.N)
		}
		mu.Unlock()
	}
}

// Relay is the end in the app. It does not trust the guest. It returns when in
// ends, and then ends the context of the answers that are still being made.
func Relay(ctx context.Context, in io.Reader, out io.Writer, answer func(context.Context, Request) Answer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	to := json.NewEncoder(out)
	send := func(n uint64, a Answer) {
		mu.Lock()
		defer mu.Unlock()
		to.Encode(numberedAnswer{n, a})
	}
	busy := make(chan struct{}, maxAtOnce)
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, maxRequest)
	for lines.Scan() {
		var r numberedRequest
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
			return err
		}
		select {
		case busy <- struct{}{}:
			go func() {
				a := answer(ctx, r.Request)
				<-busy
				send(r.N, a)
			}()
		default:
			send(r.N, Answer{Error: "too many requests at once; wait for the others"})
		}
	}
	return lines.Err()
}
