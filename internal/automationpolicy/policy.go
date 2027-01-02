// Copyright (c) 2025 Reliant Labs
// Package automationpolicy holds the explicit delegation policy for standing work.
//
//forge:exclude-contract: concrete policy values and context helpers
package automationpolicy

import (
	"context"
	"time"
)

type revisionKey struct{}

// WithRevision binds the approved activation revision through the app RPC to
// the storage row lock, closing the preview-to-write race.
func WithRevision(ctx context.Context, revision time.Time) context.Context {
	return context.WithValue(ctx, revisionKey{}, revision)
}
func Revision(ctx context.Context) (time.Time, bool) {
	r, ok := ctx.Value(revisionKey{}).(time.Time)
	return r, ok
}

func Refusal() string {
	return "This activation change needs the owner's approval card, and an unattended run cannot show one. Ask the owner to make it in an interactive chat, or to relax Settings > Automations > Automation approvals."
}

// Execution is supplied by the workflow runtime, never by model parameters.
type Execution struct {
	Unattended bool
	Approvals  map[string]string // tool call id -> approved preview hash
	// Connections maps an approved propose_connection call to the id of the
	// connection the person made on its card (tool call id -> connection id).
	Connections map[string]string
	// ApprovalIDs maps an approved run_with_secrets call to the id of the
	// approval its card was (tool call id -> approval id): the one-use
	// secret-exec ticket is bound to it.
	ApprovalIDs map[string]string
	// ChangeApprovalGrants maps an approved manage_change call whose card a
	// person approved from the Reliant app to the control plane's grant id
	// (tool call id -> grant id).
	ChangeApprovalGrants map[string]string
	// StatusNoticeGrants maps an approved manage_status_notice call to the
	// control plane's grant the chat's owner gave on its card (tool call id ->
	// grant id).
	StatusNoticeGrants map[string]string
	// ChatID and RunID are the chat and root run the server is executing, as
	// the workflow recorded them: never a tool argument's word. RunID is ""
	// for a run with no org.
	ChatID, RunID string
}
type executionKey struct{}

func WithExecution(ctx context.Context, e Execution) context.Context {
	return context.WithValue(ctx, executionKey{}, e)
}
func From(ctx context.Context) Execution { e, _ := ctx.Value(executionKey{}).(Execution); return e }

// Actor attributes an atomic configuration audit entry to its originating call.
type Actor struct{ ChatID, RunID, ToolCallID string }
type actorKey struct{}

func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}
func ActorFrom(ctx context.Context) Actor { a, _ := ctx.Value(actorKey{}).(Actor); return a }
