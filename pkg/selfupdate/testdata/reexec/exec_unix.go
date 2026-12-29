//go:build unix

package main

import (
	"fmt"
	"syscall"

	"github.com/reliant-labs/forge/pkg/selfupdate"
)

// hookedExec is the app's own exec: the test looks for its line at the swap
// and at each revert.
var hookedExec selfupdate.ExecFunc = func(path string, argv, env []string) error {
	fmt.Println("hooked exec from", version)
	return syscall.Exec(path, argv, env)
}
