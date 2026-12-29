package main

import (
	"errors"
	"fmt"
	"os"
)

const watchFilesAre = "the first of the two handles in GO_WORKSPACE_WATCH"

// watchFiles are the files that --watch-network uses. A process of Windows
// gets handles whose numbers it has to be told.
func watchFiles() (configs, reports *os.File, err error) {
	var c, r uintptr
	if _, err := fmt.Sscanf(os.Getenv("GO_WORKSPACE_WATCH"), "%d,%d", &c, &r); err != nil {
		return nil, nil, errors.New("--watch-network needs the handles in GO_WORKSPACE_WATCH")
	}
	return os.NewFile(c, "configurations"), os.NewFile(r, "reports"), nil
}
