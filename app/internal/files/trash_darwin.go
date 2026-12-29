package files

import (
	"errors"

	"github.com/ebitengine/purego/objc"

	"go-workspace/app/internal/cocoa"
)

// trash moves path to the Trash, as Finder does.
func trash(path string) (err error) {
	cocoa.Call(func() {
		file := cocoa.Class("NSURL").Send(cocoa.Sel("fileURLWithPath:"), cocoa.NsString(path))
		var problem objc.ID
		manager := cocoa.Class("NSFileManager").Send(cocoa.Sel("defaultManager"))
		if !objc.Send[bool](manager, cocoa.Sel("trashItemAtURL:resultingItemURL:error:"), file, uintptr(0), &problem) {
			err = errors.New("macOS did not move it to the Trash")
			if problem != 0 {
				err = errors.New(cocoa.GoString(problem.Send(cocoa.Sel("localizedDescription"))))
			}
		}
	})
	return err
}
