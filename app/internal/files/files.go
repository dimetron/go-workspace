// Package files reads and writes files for the window: what the ones of a
// project and those of the Mac itself have in common, and the latter.
package files

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxText = 1 << 20  // the most that is shown and edited of a text
	MaxView = 32 << 20 // the most that a page loads of one file
)

// ErrChanged keeps an edit from undoing that of a program or of someone else.
var ErrChanged = errors.New("the file has changed since it was opened")

// Entry is one file or folder.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	// Hidden is for the attribute of Windows. Elsewhere the name tells.
	Hidden bool `json:"hidden,omitempty"`
}

// Sort puts folders first.
func Sort(entries []Entry) {
	slices.SortStableFunc(entries, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

// Text is a file to edit. The version tells whether it has changed since.
type Text struct {
	Text    string `json:"text"`
	Version string `json:"version"`
	// ReadOnly says that it cannot be saved there, such as on a computer with an
	// older go-workspace.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// NewText checks that b, of which at most MaxText+1 bytes were read, is a text.
func NewText(b []byte) (Text, error) {
	switch {
	case bytes.IndexByte(b, 0) >= 0:
		return Text{}, errors.New("this file is not text")
	case len(b) > MaxText:
		return Text{}, errors.New("this file is larger than 1 MB")
	case !utf8.Valid(b):
		return Text{}, errors.New("this file is not text")
	}
	return Text{Text: string(b), Version: Version(b)}, nil
}

// Version is the SHA-256 of a file, as sha256sum prints it.
func Version(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
