// wifi is the radio command inside the Linux guest.
package main

import (
	"os"

	"go-workspace/internal/wificli"
)

func main() {
	os.Exit(wificli.Main(wificli.DefaultID, wificli.FirmwarePath, os.Args[1:], os.Stdout, os.Stderr))
}
