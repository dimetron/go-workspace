package workspace

import "golang.org/x/sys/windows"

// diskSpace returns the size of the disk that a folder is on, and what is free.
func diskSpace(folder string) (total, free int64, err error) {
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return 0, 0, err
	}
	var available, all uint64
	if err := windows.GetDiskFreeSpaceEx(name, &available, &all, nil); err != nil {
		return 0, 0, err
	}
	return int64(all), int64(available), nil
}
