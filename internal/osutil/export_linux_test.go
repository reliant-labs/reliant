// Copyright (c) 2026 Reliant Labs
//go:build linux

package osutil

// What the tests outside the package (graceful_cancel_cgroup_linux_test.go)
// share with those in it.
const ConditionTimeout = conditionTimeout

var (
	AwaitTrapInstalled = awaitTrapInstalled
	AwaitPIDFile       = awaitPIDFile
	AwaitGone          = awaitGone
)
