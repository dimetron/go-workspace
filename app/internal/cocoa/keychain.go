package cocoa

import (
	"runtime"

	"github.com/ebitengine/purego/objc"
)

// Call runs f with an autorelease pool, which Cocoa needs on every thread.
func Call(f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	f()
}

func NsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func GoString(id objc.ID) string { return objc.Send[string](id, objc.RegisterName("UTF8String")) }
