// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// The activities' side of authz.ChatMayUseMachine. Every step of a run that
// would reach a machine for a project asks here first.

// chatMayUseMachine is authz.ChatMayUseMachine for a step of a run, its
// refusal logged.
func chatMayUseMachine(ctx context.Context, chat *db.Chat, project *db.Project) error {
	err := authz.ChatMayUseMachine(ctx, chat, project)
	logMachineRefusal(ctx, err, chat, project)
	return err
}

// logMachineRefusal logs a refusal once a run (and project) on each worker,
// however many of its steps meet it.
func logMachineRefusal(ctx context.Context, err error, chat *db.Chat, project *db.Project) {
	if !errors.Is(err, authz.ErrChatNotProjectOwners) || chat == nil || project == nil {
		return
	}
	run := chat.ID
	if activity.IsActivity(ctx) {
		run = activity.GetInfo(ctx).WorkflowExecution.ID
	}
	if refusedRuns.first(run + "\x00" + project.ID) {
		logging.WarnContext(ctx, authz.ChatMachineRefusedLog, "chat_id", chat.ID, "project_id", project.ID, "run_id", run)
	}
}

// machineCheckFailed is whether err is no answer rather than a refusal: the
// step uses no machine, and is tried again where it can be.
func machineCheckFailed(err error) bool {
	return err != nil && !errors.Is(err, authz.ErrChatNotProjectOwners)
}

// machineCheckFailedText is what a call is told when there is no answer.
const machineCheckFailedText = "Couldn't check whether this chat can use a machine for this project. No machine tools ran; try again"

// machineRefusal is what a call is told that may not use a machine for
// project, or nothing.
func machineRefusal(ctx context.Context, chat *db.Chat, project *db.Project) string {
	switch err := chatMayUseMachine(ctx, chat, project); {
	case err == nil:
		return ""
	case machineCheckFailed(err):
		logging.WarnContext(ctx, "[ChatMachine] Could not check whether the chat may use a machine", "error", err)
		return machineCheckFailedText
	default:
		return err.Error()
	}
}

// machineRefusedError ends a node that needs a machine the chat may not use:
// trying again gets the same answer. A check that failed is left to retry.
func machineRefusedError(err error) error {
	if machineCheckFailed(err) {
		return err
	}
	return temporal.NewApplicationErrorWithOptions(err.Error(), "NoMachine",
		temporal.ApplicationErrorOptions{NonRetryable: true, Cause: err})
}

// refusedRuns remembers which refusals were logged. It is emptied when it
// grows large, which costs at most a repeated line.
var refusedRuns = &onceSet{}

type onceSet struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

const onceSetMax = 4096

func (s *onceSet) first(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.seen[key]; ok {
		return false
	}
	if s.seen == nil || len(s.seen) >= onceSetMax {
		s.seen = map[string]struct{}{}
	}
	s.seen[key] = struct{}{}
	return true
}

// runMayUseMachine is authz.ChatMayUseAMachine for what a run does for the
// chat as a whole, its refusal logged.
func runMayUseMachine(ctx context.Context, lister ChatProjectLister, projects authz.ProjectByID, chat *db.Chat, primary *db.Project) error {
	err := authz.ChatMayUseAMachine(ctx, chat, primary, lister, projects)
	logMachineRefusal(ctx, err, chat, primary)
	return err
}
