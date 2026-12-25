// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/reliant-labs/reliant/internal/groupworkspace"
)

// GroupWorkspaceTimeoutMs bounds one group-folder command. It is a stat and
// a readlink per project, and the chat runs without the folder rather than
// wait for it.
const GroupWorkspaceTimeoutMs int32 = 10_000

// EnsureGroupWorkspace asks the daemon selector reaches to make a group chat's
// folder hold req's links (groupworkspace.EnsureCommand) and returns its
// answer. Like every tool-time send it never wakes a machine. A daemon older
// than the command answers with an error, as does one that is asleep: the
// caller then runs the chat as it always did.
func EnsureGroupWorkspace(ctx context.Context, router DaemonRouter, userID string, selector *DaemonSelector, req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
	if router == nil {
		return nil, fmt.Errorf("daemon router not configured: cannot set up group chat %s's folder", req.ChatID)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal %s: %w", groupworkspace.EnsureCommand, err)
	}
	raw, err := SendDaemonCommandForSelector(ctx, router, userID, selector, groupworkspace.EnsureCommand, payload, GroupWorkspaceTimeoutMs)
	if err != nil {
		return nil, err
	}
	var resp groupworkspace.EnsureResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("%w: unreadable %s answer: %v", errDaemonReportedFailure, groupworkspace.EnsureCommand, err)
	}
	return &resp, nil
}

// GroupWorkspaceUnanswered reports whether a failed EnsureGroupWorkspace says
// nothing about the folder: the daemon refused it for a moment
// (ErrRecoveryFinalizing), or gave no answer at all (a timeout, a dropped
// connection, a machine that is away, a cancelled caller). Asking again may
// work, and the folder is still what the last answer said. False for the
// daemon's own failure (one too old for the command included), an answer that
// cannot be read, and when the user has no such machine: waiting on those
// would hold the chat up for good.
func GroupWorkspaceUnanswered(err error) bool {
	if err == nil || IsNoDaemon(err) {
		return false
	}
	return !errors.Is(err, errDaemonReportedFailure) || IsRecoveryFinalizing(err)
}

// RemoveGroupWorkspace asks the daemon selector reaches to remove a group
// chat's folder (groupworkspace.RemoveCommand): its links and the folder,
// never what they link to. Best effort; it never wakes a machine.
func RemoveGroupWorkspace(ctx context.Context, router DaemonRouter, userID string, selector *DaemonSelector, chatID string) (*groupworkspace.RemoveResponse, error) {
	if router == nil {
		return nil, fmt.Errorf("daemon router not configured: cannot remove group chat %s's folder", chatID)
	}
	payload, err := json.Marshal(groupworkspace.RemoveRequest{ChatID: chatID})
	if err != nil {
		return nil, fmt.Errorf("marshal %s: %w", groupworkspace.RemoveCommand, err)
	}
	raw, err := SendDaemonCommandForSelector(ctx, router, userID, selector, groupworkspace.RemoveCommand, payload, GroupWorkspaceTimeoutMs)
	if err != nil {
		return nil, err
	}
	var resp groupworkspace.RemoveResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("unmarshal %s response: %w", groupworkspace.RemoveCommand, err)
	}
	return &resp, nil
}
