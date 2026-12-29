//go:build darwin

package browser

import (
	"context"
	"crypto/rand"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"

	"go-workspace/app/internal/cocoa"
	"go-workspace/app/internal/macshell"
	"go-workspace/app/internal/remote"
)

// A tab can show a file and what it needs from the folder around it, such as its
// pictures and styles. WebKit asks for them with URLs of a scheme of our own, so
// that files of a workspace, which may be on another computer, work like those
// of this Mac. The host of a URL is a secret of the tab: no page can guess one.
const fileScheme = "workspace-file"

// folder is what a tab may show: everything below root.
type folder struct {
	place string // a workspace, or the Mac itself
	root  string // a full path there
	key   string
}

// path is the file that a URL stands for.
func (f folder) path(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != fileScheme || u.Host != f.key {
		return "", false
	}
	return path.Join(f.root, path.Clean("/"+u.Path)), true
}

// onMac tells whether a place is a Mac itself and not one of its workspaces.
func onMac(place string) bool {
	if _, id, ok := remote.RemoteID(place); ok {
		place = id
	}
	return place == macshell.Place
}

// fileAddress finds out whether an address is that of a file, and where. A path
// is one in the place of the tab. The file: of a workspace's tab is the Mac's.
func fileAddress(place, address string) (string, string, bool) {
	address = strings.TrimSpace(address)
	if strings.HasPrefix(address, "file:") {
		u, err := url.Parse(address)
		if err != nil || u.Host != "" && u.Host != "localhost" || !path.IsAbs(u.Path) {
			return "", "", false
		}
		if !onMac(place) {
			place = macshell.Place
		}
		return place, path.Clean(u.Path), true
	}
	if path.IsAbs(address) {
		return place, path.Clean(address), true
	}
	return "", "", false
}

// rootOf is the folder that a page may use files of: its project, or else the
// folder that it is in.
func rootOf(place, file string) string {
	if rest, ok := strings.CutPrefix(file, "/projects/"); ok && !onMac(place) {
		if name, _, ok := strings.Cut(rest, "/"); ok {
			return "/projects/" + name
		}
	}
	return path.Dir(file)
}

// show gives a tab the folder of a file, and returns the URL of the file.
func (b *Browser) show(view objc.ID, place, file string) string {
	f := folder{place, rootOf(place, file), strings.ToLower(rand.Text())}
	if old := b.folders[view]; old.place == f.place && old.root == f.root {
		f = old // so that going back works
	}
	b.folders[view] = f
	u := url.URL{Scheme: fileScheme, Host: f.key, Path: "/" + strings.TrimPrefix(strings.TrimPrefix(file, f.root), "/")}
	return u.String()
}

// startFile answers a request for a file.
func (b *Browser) startFile(_ objc.ID, _ objc.SEL, view, task objc.ID) {
	task.Send(cocoa.Sel("retain"))
	address := cocoa.GoString(task.Send(cocoa.Sel("request")).Send(cocoa.Sel("URL")).Send(cocoa.Sel("absoluteString")))
	f := b.folders[view]
	file, ok := f.path(address)
	ctx, cancel := context.WithCancel(context.Background())
	b.asked[task] = cancel
	go func() {
		defer cancel()
		err := errors.New("this page may not use this file")
		var body []byte
		if ok {
			body, err = b.Remotes.Bytes(ctx, b.Projects, f.place, file)
		}
		application.InvokeAsync(func() {
			cocoa.Call(func() {
				defer task.Send(cocoa.Sel("release"))
				if _, wanted := b.asked[task]; !wanted {
					return // WebKit throws an exception at an answer that comes too late
				}
				delete(b.asked, task)
				status := http.StatusOK
				kind := contentType(file, body)
				if err != nil {
					status, kind, body = http.StatusNotFound, "text/plain; charset=utf-8", []byte(err.Error())
				}
				answer(task, address, status, headers(f.place, kind), body)
			})
		})
	}()
}

func (b *Browser) stopFile(_ objc.ID, _ objc.SEL, _, task objc.ID) {
	if cancel, ok := b.asked[task]; ok {
		cancel()
		delete(b.asked, task)
	}
}

func contentType(file string, body []byte) string {
	kind := map[string]string{".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".svg": "image/svg+xml",
		".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".wasm": "application/wasm"}[strings.ToLower(path.Ext(file))]
	if kind == "" {
		kind = mime.TypeByExtension(path.Ext(file))
	}
	if kind == "" {
		kind = http.DetectContentType(body)
	}
	return kind
}

// headers has WebKit read files again each time. A page from a folder of the Mac
// may be a download, so its programs get no access to the files around it. Its
// pictures and styles load all the same.
func headers(place, kind string) map[string]string {
	h := map[string]string{"Content-Type": kind, "Cache-Control": "no-store"}
	if k, _, _ := strings.Cut(kind, ";"); onMac(place) && (k == "text/html" || k == "image/svg+xml" || strings.HasSuffix(k, "xml")) {
		h["Content-Security-Policy"] = "sandbox allow-scripts allow-forms allow-popups allow-modals"
	}
	return h
}

func answer(task objc.ID, address string, status int, headers map[string]string, body []byte) {
	fields := cocoa.Class("NSMutableDictionary").Send(cocoa.Sel("dictionary"))
	for k, v := range headers {
		fields.Send(cocoa.Sel("setObject:forKey:"), cocoa.NsString(v), cocoa.NsString(k))
	}
	u := cocoa.Class("NSURL").Send(cocoa.Sel("URLWithString:"), cocoa.NsString(address))
	response := cocoa.Class("NSHTTPURLResponse").Send(cocoa.Sel("alloc")).
		Send(cocoa.Sel("initWithURL:statusCode:HTTPVersion:headerFields:"), u, status, cocoa.NsString("HTTP/1.1"), fields)
	defer response.Send(cocoa.Sel("release"))
	task.Send(cocoa.Sel("didReceiveResponse:"), response)
	if len(body) > 0 {
		data := cocoa.Class("NSData").Send(cocoa.Sel("dataWithBytes:length:"), unsafe.Pointer(&body[0]), len(body))
		task.Send(cocoa.Sel("didReceiveData:"), data)
	}
	task.Send(cocoa.Sel("didFinish"))
}

// decide keeps the tabs with files of this Mac to these: they do not use the
// network of a workspace. A link to the web opens in the user's own browser.
func (b *Browser) decide(_ objc.ID, _ objc.SEL, view, action, handler objc.ID) {
	const cancel, allow = 0, 1
	const clicked = 0
	policy := allow
	frame := action.Send(cocoa.Sel("targetFrame"))
	if b.places[view] == macshell.Place && (frame == 0 || objc.Send[bool](frame, cocoa.Sel("isMainFrame"))) {
		u := action.Send(cocoa.Sel("request")).Send(cocoa.Sel("URL"))
		switch scheme := cocoa.GoString(u.Send(cocoa.Sel("scheme"))); {
		case scheme == fileScheme || scheme == "about":
		case (scheme == "http" || scheme == "https") && objc.Send[int](action, cocoa.Sel("navigationType")) == clicked:
			policy = cancel
			cocoa.Class("NSWorkspace").Send(cocoa.Sel("sharedWorkspace")).Send(cocoa.Sel("openURL:"), u)
		default:
			policy = cancel
		}
	}
	callBlock(handler, uintptr(policy))
}

// callBlock calls a block of Objective-C, whose function is its third word.
func callBlock(block objc.ID, args ...uintptr) {
	fn := *(*uintptr)(unsafe.Add(*(*unsafe.Pointer)(unsafe.Pointer(&block)), 16))
	purego.SyscallN(fn, append([]uintptr{uintptr(block)}, args...)...)
}
