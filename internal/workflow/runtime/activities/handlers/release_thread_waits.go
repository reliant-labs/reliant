// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ReleaseThreadWaitsInput is defined in activities/types: this activity runs
// as a local activity, whose input must already be the registered parameter
// type, so the workflow names it too.
type ReleaseThreadWaitsInput = types.ReleaseThreadWaitsInput

// ReleaseThreadWaitsOutput is the output of the ReleaseThreadWaits activity.
type ReleaseThreadWaitsOutput struct{}

// ReleaseThreadWaitsActivity tells a running execute_tools batch to end its
// waits, so a continue-as-new handoff is not held by one
// (runtime/wait_release.go). It only records the request; the batch's own poll
// acts on it (execute_tools_preemption.go).
type ReleaseThreadWaitsActivity struct {
	waits WaitReleaseWriter
}

// NewReleaseThreadWaitsActivity creates a ReleaseThreadWaitsActivity.
func NewReleaseThreadWaitsActivity(deps ReleaseThreadWaitsDeps) *ReleaseThreadWaitsActivity {
	return &ReleaseThreadWaitsActivity{waits: deps.Waits}
}

// Name returns the activity name for registration.
func (a *ReleaseThreadWaitsActivity) Name() string {
	return "ReleaseThreadWaits"
}

// Execute records the release on the thread. Writing it again changes nothing.
func (a *ReleaseThreadWaitsActivity) Execute(ctx context.Context, input ReleaseThreadWaitsInput) (ReleaseThreadWaitsOutput, error) {
	if a.waits == nil {
		return ReleaseThreadWaitsOutput{}, nil
	}
	return ReleaseThreadWaitsOutput{}, a.waits.SetThreadWaitReleaseKey(ctx, input.ChatID, input.Thread, input.Key)
}
