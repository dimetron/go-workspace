//go:build darwin

package browser

import (
	_ "embed"
	"errors"
	"sync"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/cocoa"
)

var errChanged = errors.New("the page changed before something was picked")

// Find marks the next place with a text, or the one before, and tells whether
// there is one.
func (b *Browser) Find(id int, text string, back bool) (bool, error) {
	if text == "" {
		return true, nil
	}
	found := make(chan bool, 1)
	done := objc.NewBlock(func(_ objc.Block, result objc.ID) {
		found <- objc.Send[bool](result, cocoa.Sel("matchFound"))
	})
	defer done.Release()
	err := b.with(id, func(view objc.ID) {
		how := cocoa.Class("WKFindConfiguration").Send(cocoa.Sel("new"))
		defer how.Send(cocoa.Sel("release"))
		how.Send(cocoa.Sel("setBackwards:"), back)
		how.Send(cocoa.Sel("setWraps:"), true)
		view.Send(cocoa.Sel("findString:withConfiguration:completionHandler:"), cocoa.NsString(text), how, done)
	})
	if err != nil {
		return false, err
	}
	select {
	case f := <-found:
		return f, nil
	case <-time.After(5 * time.Second):
		return false, errors.New("the page does not answer")
	}
}

// run runs a script in our own world of the page.
func (b *Browser) run(id int, script string) error {
	return b.with(id, func(view objc.ID) {
		view.Send(cocoa.Sel("callAsyncJavaScript:arguments:inFrame:inContentWorld:completionHandler:"),
			cocoa.NsString(script), objc.ID(0), objc.ID(0), ourWorld(), objc.ID(0))
	})
}

// ourWorld is kept for good: WebKit forgets a world that nobody holds, and makes
// another one for the same name, which knows nothing of the first.
var ourWorld = sync.OnceValue(func() objc.ID {
	return cocoa.Class("WKContentWorld").Send(cocoa.Sel("worldWithName:"), cocoa.NsString("go-workspace")).Send(cocoa.Sel("retain"))
})

//go:embed pick.js
var pickScript string

// Pick lets the user click on a part of the page, and describes it: where it is,
// its HTML and its look, for an agent that is to change it. It is empty if the
// user presses Escape, or picks again. The script runs in a world of its own,
// which the page cannot see or change. What it returns is still the page's text.
func (b *Browser) Pick(id int) (string, error) {
	type result struct {
		text string
		err  error
	}
	picked := make(chan result, 1)
	loads := 0
	done := objc.NewBlock(func(_ objc.Block, value, failure objc.ID) {
		r := result{}
		if failure != 0 { // such as another page
			r.err = errChanged
		} else if value != 0 && objc.Send[bool](value, cocoa.Sel("isKindOfClass:"), objc.ID(objc.GetClass("NSString"))) {
			r.text = cocoa.GoString(value)
		}
		picked <- r
	})
	defer done.Release()
	err := b.with(id, func(view objc.ID) {
		loads = b.loads[view]
		view.Send(cocoa.Sel("callAsyncJavaScript:arguments:inFrame:inContentWorld:completionHandler:"),
			cocoa.NsString(pickScript), objc.ID(0), objc.ID(0), ourWorld(), done)
		objc.ID(b.Window()).Send(cocoa.Sel("makeFirstResponder:"), view) // for Escape
	})
	if err != nil {
		return "", err
	}
	gone := time.NewTicker(time.Second)
	defer gone.Stop()
	for {
		select {
		case r := <-picked:
			return r.text, r.err
		case <-gone.C:
			// WebKit gives no answer for a page that it keeps for going back.
			err := application.InvokeSyncWithError(func() error {
				if view := b.views[id]; view == 0 {
					return errNoTab
				} else if b.loads[view] != loads {
					return errChanged
				}
				return nil
			})
			if err != nil {
				return "", err
			}
		}
	}
}
