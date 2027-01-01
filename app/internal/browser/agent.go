//go:build darwin

package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/cocoa"
	"go-workspace/internal/tabs"
)

// Programs in a workspace, such as agents, can open tabs with the command browser,
// and read what they show. They reach only these tabs, which have cookies of their
// own and show no files: so they see neither what the user is signed in to in the
// other tabs, nor files of this Mac.

const (
	maxAgentTabs = 10
	pageTimeout  = 10 * time.Second // for the app's page, and for answers of a web page
	loadTimeout  = 30 * time.Second
	maxContent   = 4 << 20 // UTF-16 units
)

var (
	errNotAgents = errors.New("there is no such tab; list shows the tabs that this command opened")
	errNoPage    = errors.New("there is no web page in this tab")
)

// wish is a tab that a program asked for and that the app's page has to make.
type wish struct {
	workspace, address string
	made               chan made
}

type made struct {
	id  int
	err error
}

// Wish is the event for the app's page.
type Wish struct {
	Workspace string `json:"workspace"`
	Project   string `json:"project"`
	Address   string `json:"address"`
	Number    int    `json:"number"`
}

// Answer does what a program in a workspace asks for.
func (b *Browser) Answer(ctx context.Context, workspace string, r tabs.Request) tabs.Answer {
	a, err := b.answer(ctx, workspace, r)
	if err != nil {
		a.Error = err.Error()
	}
	return a
}

func (b *Browser) answer(ctx context.Context, workspace string, r tabs.Request) (a tabs.Answer, err error) {
	id := r.ID
	switch r.Do {
	case tabs.List:
		for _, id := range b.agentTabs(workspace) {
			if p, err := b.State(id); err == nil { // else it was just closed
				a.Tabs = append(a.Tabs, describe(id, p))
			}
		}
		return a, nil
	case tabs.Open:
		if id, err = b.openAgent(ctx, workspace, r); err != nil {
			return a, err
		}
		return b.loaded(ctx, id)
	}
	if !slices.Contains(b.agentTabs(workspace), id) {
		return a, errNotAgents
	}
	switch r.Do {
	case tabs.Go:
		if err := b.Load(id, r.Address); err != nil {
			return a, err
		}
		return b.loaded(ctx, id)
	case tabs.Text:
		return b.content(ctx, id, `document.body?.innerText`)
	case tabs.HTML:
		return b.content(ctx, id, `document.documentElement?.outerHTML`)
	case tabs.Close:
		if err := b.Close(id); err != nil {
			return a, err
		}
		b.Emit("browser-closed", id)
		return a, nil
	}
	return a, errors.New("this version of the app does not know " + r.Do)
}

func describe(id int, p Page) tabs.Tab { return tabs.Tab{ID: id, URL: p.URL, Title: p.Title} }

// agentTabs are the tabs that programs of a workspace may use.
func (b *Browser) agentTabs(workspace string) []int {
	return application.InvokeSyncWithResult(func() (ids []int) {
		for _, id := range slices.Sorted(maps.Keys(b.agents)) {
			if b.agents[id] == workspace {
				ids = append(ids, id)
			}
		}
		return ids
	})
}

// openAgent has the app's page make a tab, as it numbers and shows all of them.
func (b *Browser) openAgent(ctx context.Context, workspace string, r tabs.Request) (int, error) {
	address, err := webAddress(r.Address)
	if err != nil {
		return 0, err
	}
	w := &wish{workspace, address, make(chan made, 1)}
	open := len(b.agentTabs(workspace))
	b.wishing.Lock()
	for _, other := range b.wishes {
		if other.workspace == workspace {
			open++
		}
	}
	if open >= maxAgentTabs {
		b.wishing.Unlock()
		return 0, fmt.Errorf("%d tabs are open already; close one first", maxAgentTabs)
	}
	b.wished++
	number := b.wished
	if b.wishes == nil {
		b.wishes = map[int]*wish{}
	}
	b.wishes[number] = w
	b.wishing.Unlock()
	b.Emit("browser-wish", Wish{workspace, r.Project, address, number})
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	select {
	case m := <-w.made:
		return m.id, m.err
	case <-ctx.Done():
	}
	b.take(number)
	return 0, errors.New("the window did not open a tab")
}

// take returns a wish that nobody has taken yet.
func (b *Browser) take(number int) *wish {
	b.wishing.Lock()
	defer b.wishing.Unlock()
	w := b.wishes[number]
	delete(b.wishes, number)
	return w
}

// OpenWish is Open for the tab that a program asked for.
func (b *Browser) OpenWish(number, id int) error {
	w := b.take(number)
	if w == nil {
		return errNoTab
	}
	err := b.open(w.workspace, id, w.address, true)
	w.made <- made{id, err}
	return err
}

// loaded waits until tab id has loaded its page.
func (b *Browser) loaded(ctx context.Context, id int) (a tabs.Answer, err error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	for still := 0; ; {
		p, err := b.State(id)
		if err != nil {
			return a, err
		}
		a.Tabs = []tabs.Tab{describe(id, p)}
		if p.Error != "" {
			return a, errors.New(p.Error)
		}
		if still++; p.Loading {
			still = 0
		}
		if still > 1 { // an error, or a page that a script goes on to, can come a moment later
			return a, nil
		}
		select {
		case <-ctx.Done():
			return a, errors.New("the page still loads; read it later with text or html")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// content evaluates what in the page of tab id, in a world that the page cannot
// change. The address comes with it, as another page can come at any time.
func (b *Browser) content(ctx context.Context, id int, what string) (a tabs.Answer, err error) {
	type result struct {
		text string
		ok   bool
	}
	got := make(chan result, 1)
	done := objc.NewBlock(func(_ objc.Block, value, failure objc.ID) {
		if failure != 0 || value == 0 || !objc.Send[bool](value, cocoa.Sel("isKindOfClass:"), objc.ID(objc.GetClass("NSString"))) {
			got <- result{}
			return
		}
		got <- result{cocoa.GoString(value), true}
	})
	defer done.Release()
	script := fmt.Sprintf(`const all = String(%s ?? ""), max = %d;
return JSON.stringify({ url: location.href, text: all.slice(0, max).toWellFormed(), cut: all.length > max });`, what, maxContent)
	trouble := ""
	err = b.with(id, func(view objc.ID) {
		// Until the new page comes, and if it fails, WebKit still has the one before.
		if trouble = b.failures[view]; trouble == "" && b.loads[view] < b.wanted[view] && objc.Send[bool](view, cocoa.Sel("isLoading")) {
			trouble = "the page is not there yet; try again"
		}
		if trouble != "" {
			return
		}
		view.Send(cocoa.Sel("callAsyncJavaScript:arguments:inFrame:inContentWorld:completionHandler:"),
			cocoa.NsString(script), objc.ID(0), objc.ID(0), ourWorld(), done)
	})
	if err == nil && trouble != "" {
		err = errors.New(trouble)
	}
	if err != nil {
		return a, err
	}
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	select {
	case r := <-got:
		if !r.ok {
			return a, errors.New("the page changed while it was read; try again")
		}
		var page struct {
			URL, Text string
			Cut       bool
		}
		if err := json.Unmarshal([]byte(r.text), &page); err != nil {
			return a, err
		}
		if !strings.HasPrefix(page.URL, "http://") && !strings.HasPrefix(page.URL, "https://") {
			return a, errNoPage
		}
		a.Text, a.Cut = page.Text, page.Cut
		return a, nil
	case <-ctx.Done():
		return a, errors.New("the page does not answer")
	}
}
