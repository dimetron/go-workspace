//go:build unix

package workspace

import "golang.org/x/sys/unix"

// diskSpace returns the size of the disk that a folder is on, and what is free.
func diskSpace(folder string) (total, free int64, err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(folder, &fs); err != nil {
		return 0, 0, err
	}
	return int64(fs.Blocks) * int64(fs.Bsize), int64(fs.Bavail) * int64(fs.Bsize), nil
}
