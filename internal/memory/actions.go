// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/serveraction"
)

// ServerActions binds the memory group's server actions
// (serveraction.MemoryPrepareConsolidation and MemoryApplyConsolidation) to
// svc, for the worker's dispatcher (app.workerServerActionHandlers). Each
// acts for the run's owner (Principal.UserID), on their memory only, and
// refuses a run that outside-authored input started.
func ServerActions(svc Service) map[string]serveraction.Handler {
	return map[string]serveraction.Handler{
		serveraction.MemoryPrepareConsolidation: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			if err := authorizeConsolidation(ctx, svc, req); err != nil {
				return nil, err
			}
			var in PrepareConsolidationRequest
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			in.ActorUserID, in.RunID = req.Principal.UserID, req.Invocation.RunID
			batch, err := svc.PrepareConsolidation(ctx, in)
			if err != nil {
				return nil, actionError(err)
			}
			return result(batch, prepareSummary(batch))
		}),
		serveraction.MemoryApplyConsolidation: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			if err := authorizeConsolidation(ctx, svc, req); err != nil {
				return nil, err
			}
			var in ApplyConsolidationRequest
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			in.ActorUserID, in.RunID = req.Principal.UserID, req.Invocation.RunID
			rep, err := svc.ApplyConsolidation(ctx, in)
			if err != nil {
				return nil, actionError(err)
			}
			return result(rep, applySummary(rep))
		}),
	}
}

// authorizeConsolidation checks the destination as well as the trigger: source
// thread isolation cannot protect personal data published into a shared run.
func authorizeConsolidation(ctx context.Context, svc Service, req *serveraction.Request) error {
	if err := trustedRun(req); err != nil {
		return err
	}
	if req.Principal.ActingIdentity != "" || req.Invocation.ChatID == "" {
		return serveraction.Errorf(serveraction.CodePermissionDenied, "memory consolidation requires an owner-private chat")
	}
	scope, err := svc.ScopeFor(ctx, ScopeRequest{ActorUserID: req.Principal.UserID, ChatID: req.Invocation.ChatID})
	if err != nil {
		return actionError(err)
	}
	if scope.Check() != nil || !scope.Personal() {
		return serveraction.Errorf(serveraction.CodePermissionDenied, "memory consolidation requires an owner-private chat")
	}
	return nil
}

// trustedRun refuses a run a webhook delivery or a provider event (an email,
// a Slack message) started: its workflow acts on text an outsider wrote, so
// it may neither read the owner's chats and memory out of this batch nor
// write what it "learned" into them (MEMORY_DESIGN.md §11, memory poisoning).
func trustedRun(req *serveraction.Request) error {
	switch core.TriggerEventKind(req.Provenance.Trigger) {
	case "manual", core.TriggerEventKindSchedule, core.TriggerEventKindChatStart:
		return nil
	default:
		return serveraction.Errorf(serveraction.CodePermissionDenied,
			"%s requires a trusted root trigger, got %q", req.Name, req.Provenance.Trigger)
	}
}

// decodeParams reads the node's checked `with:` into v.
func decodeParams(params map[string]any, v any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return serveraction.Errorf(serveraction.CodeInvalidArgument, "params are not JSON: %v", err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return serveraction.Errorf(serveraction.CodeInvalidArgument, "params: %v", err)
	}
	return nil
}

// result is v as the node's JSON-shaped data.
func result(v any, content string) (*serveraction.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("memory action result: %w", err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("memory action result: %w", err)
	}
	return &serveraction.Result{Data: data, Content: content}, nil
}

// actionError publishes a service error the workflow's author should read
// with its client-safe message; anything else stays internal (logged by the
// dispatcher, never recorded in the run).
func actionError(err error) error {
	var ce *connect.Error
	if !errors.As(svcerr.Wrap(err), &ce) {
		return err
	}
	var code string
	var retryable bool
	switch ce.Code() {
	case connect.CodeInvalidArgument:
		code = serveraction.CodeInvalidArgument
	case connect.CodePermissionDenied:
		code = serveraction.CodePermissionDenied
	case connect.CodeNotFound:
		code = serveraction.CodeNotFound
	case connect.CodeFailedPrecondition:
		code = serveraction.CodeFailedPrecondition
	case connect.CodeAlreadyExists:
		code = serveraction.CodeAlreadyExists
	case connect.CodeAborted:
		code, retryable = serveraction.CodeAborted, true
	case connect.CodeUnavailable:
		code, retryable = serveraction.CodeUnavailable, true
	default:
		return err
	}
	return &serveraction.Error{Code: code, Message: ce.Message(), Retryable: retryable}
}

func prepareSummary(b *ConsolidationBatch) string {
	if b.Skip != "" && b.Skip != SkipNoNewActivity {
		return "Memory: nothing to learn (" + b.Skip + ")"
	}
	return fmt.Sprintf("Memory: %d chats to learn from, %d facts due to expire", len(b.Threads), b.DueExpiry)
}

func applySummary(r *ConsolidationReport) string {
	if r.Skip != "" {
		return "Memory: nothing learned (" + r.Skip + ")"
	}
	return fmt.Sprintf("Memory: learned %d facts from %d chats, retired %d expired, flagged %d for review",
		r.Added, r.Threads, r.Expired, r.Flagged)
}
