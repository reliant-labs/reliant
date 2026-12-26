// Copyright (c) 2026 Reliant Labs

// Package testcmd holds shell text for the commands tests start.
//
// A test ends its commands in a t.Cleanup, which does not run when the test
// binary is killed: a time limit, a stopped gate. What it started then runs on
// with nobody left to end it. So a command that waits for its test gives up by
// itself.
package testcmd

import "fmt"

// polls is how often a command looks before it gives up: about five minutes,
// longer on a busy machine, and far longer than a test keeps one waiting.
const polls = 6000

// GaveUp is the exit code of a command that gave up.
const GaveUp = 97

// Until waits, in sh or bash, until the shell command cond succeeds. After
// about five minutes it exits the shell with GaveUp. The text is one
// command, which can follow a &&, and has no quotes, so it can stand inside some.
func Until(cond string) string { return until(cond, polls) }

// Idle does nothing until it is ended, or for about five minutes. The shell
// runs its traps meanwhile.
func Idle() string { return Until("false") }

func until(cond string, polls int) string {
	return fmt.Sprintf(`{ polls=0; until %s; do [ $((polls+=1)) -lt %d ] || exit %d; sleep 0.05; done; }`, cond, polls, GaveUp)
}
