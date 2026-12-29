// Package cocoa has small helpers to call Objective-C without cgo.
package cocoa

import (
	"github.com/ebitengine/purego/objc"
)

func Sel(name string) objc.SEL { return objc.RegisterName(name) }

func Class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
