//go:build !windows

package files

import "io/fs"

func isHidden(fs.DirEntry) bool { return false }
