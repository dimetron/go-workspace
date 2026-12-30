// go-workspace-guest is the app's helper inside the Linux guest.
package main

import (
	"os"

	"go-workspace/internal/inguest"
)

func main() { os.Exit(inguest.Main(os.Args[1:], os.Stdout, os.Stderr)) }
