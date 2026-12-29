//go:build unix

package main

import "os"

const watchFilesAre = "the first of file descriptors 3 and 4"

// watchFiles are the files that --watch-network uses.
func watchFiles() (configs, reports *os.File, err error) {
	return os.NewFile(3, "configurations"), os.NewFile(4, "reports"), nil
}
