// Copyright (c) 2025 Reliant Labs
package types

import (
	"fmt"
	"slices"
	"strings"
)

// Releasing a batch's waits for a continue-as-new handoff
// (runtime/wait_release.go): the workflow records the batch's key on its
// thread, and the running execute_tools activity, which polls for it, ends the
// batch's waits.

// waitToolNames are the tools whose call only waits, so ending one early loses
// nothing: the tool registry's preemptable set. Listed here because workflow
// code cannot import the registry, and pinned to it by a test. Removing a name
// changes the commands a recorded run replays, so it needs a GetVersion gate.
var waitToolNames = []string{"shell_wait", "spawn_status", "wait_for_machine"}

// IsWaitTool reports whether a call to the named tool only waits.
func IsWaitTool(name string) bool {
	return slices.Contains(waitToolNames, strings.TrimSpace(name))
}

// WaitReleaseKey names one execute_tools dispatch by what the workflow that
// schedules it and the activity that runs it both know: the run, the step, the
// loop iteration and the batch's first waiting call. Narrow on purpose: a
// release must not end a wait the thread starts later.
func WaitReleaseKey(runID, stepID string, loopIteration int, firstWaitCallID string) string {
	return fmt.Sprintf("%s/%s/%d/%s", runID, stepID, loopIteration, firstWaitCallID)
}

// ReleaseThreadWaitsInput is the input of the ReleaseThreadWaits activity. It
// runs as a local activity, so it lives here (see mailbox.go).
type ReleaseThreadWaitsInput struct {
	ChatID string `json:"chat_id" reliant:"-"`
	Thread string `json:"thread"`
	// Key is the WaitReleaseKey of the dispatch whose waits must end.
	Key string `json:"key"`
}
