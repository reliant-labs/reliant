package main

import "github.com/reliant-labs/forge/pkg/selfupdate"

// hookedExec is nil: Windows has no exec(2), and selfupdate starts the new
// binary as a new process.
var hookedExec selfupdate.ExecFunc
