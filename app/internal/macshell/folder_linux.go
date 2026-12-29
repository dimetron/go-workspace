package macshell

import (
	"os"
	"strconv"
)

func folderOf(pid int) (string, error) { return os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd") }
