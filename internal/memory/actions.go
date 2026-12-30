// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/serveraction"
)

// ServerActions binds the memory group's server actions
// (serveraction.MemoryPrepareConsolidation, MemoryApplyConsolidation,
// MemoryRecall and MemoryRemember) to svc, for the worker's dispatcher
// (app.workerServerActionHandlers). Each acts for the run's owner
// (Principal.UserID), on their memory only, and refuses a run that
// outside-authored input started.
func ServerActions(svc Service) map[string]serveraction.Handler {
	return map[string]serveraction.Handler{
		serveraction.MemoryPrepareConsolidation: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			off, err := authorizeConsolidation(ctx, svc, req)
			if err != nil {
				return nil, err
			}
			var in PrepareConsolidationRequest
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			in.ActorUserID, in.RunID = req.Principal.UserID, req.Invocation.RunID
			var batch *ConsolidationBatch
			if off {
				batch = memoryOffBatch(time.Now().UTC())
			} else if batch, err = svc.PrepareConsolidation(ctx, in); err != nil {
				return nil, actionError(err)
			}
			return result(batch, prepareSummary(batch))
		}),
		serveraction.MemoryApplyConsolidation: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			off, err := authorizeConsolidation(ctx, svc, req)
			if err != nil {
				return nil, err
			}
			var in ApplyConsolidationRequest
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			in.ActorUserID, in.RunID = req.Principal.UserID, req.Invocation.RunID
			var rep *ConsolidationReport
			if off {
				rep = &ConsolidationReport{Skip: SkipMemoryOff}
			} else if rep, err = svc.ApplyConsolidation(ctx, in); err != nil {
				return nil, actionError(err)
			}
			return result(rep, applySummary(rep))
		}),
		serveraction.MemoryRecall: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			if err := authorizeStep(ctx, svc, req); err != nil {
				return nil, err
			}
			var in recallParams
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			pol := runPolicy(req)
			read := pol.Read
			if len(in.Namespaces) > 0 {
				for _, ns := range in.Namespaces {
					if !slices.Contains(pol.Read, ns) {
						return nil, serveraction.Errorf(serveraction.CodePermissionDenied,
							"namespace %q is not one this run reads (its workflow's memory: read set is %v)", ns, pol.Read)
					}
				}
				read = in.Namespaces
			}
			kinds := make([]Kind, 0, len(in.Kinds))
			for _, k := range in.Kinds {
				kinds = append(kinds, Kind(k))
			}
			res, err := svc.Recall(ctx, RecallRequest{
				ActorUserID: req.Principal.UserID, ChatID: req.Invocation.ChatID, ThreadID: req.Invocation.ThreadID,
				Query: in.Query, Namespaces: read, Kinds: kinds, Tags: in.Tags, Key: in.Key, Limit: in.Limit,
			})
			if err != nil {
				return nil, actionError(err)
			}
			out := recallOutput{Facts: make([]stepFact, 0, len(res.Memories))}
			for _, m := range res.Memories {
				out.Facts = append(out.Facts, toStepFact(m))
			}
			if len(out.Facts) > 0 {
				out.Fact = &out.Facts[0]
			}
			return result(out, fmt.Sprintf("Memory: %d facts recalled", len(out.Facts)))
		}),
		serveraction.MemoryRemember: serveraction.HandlerFunc(func(ctx context.Context, req *serveraction.Request) (*serveraction.Result, error) {
			if err := authorizeStep(ctx, svc, req); err != nil {
				return nil, err
			}
			var in rememberParams
			if err := decodeParams(req.Params, &in); err != nil {
				return nil, err
			}
			pol := runPolicy(req)
			kind := Kind(in.Kind)
			if kind == "" {
				kind = KindNote
			}
			// Once per scheduled execution of the node (a Temporal retry of
			// it writes nothing more), or once per the author's key in the
			// run's write namespace.
			var idem string
			switch {
			case in.IdempotencyKey != "":
				idem = "step:" + pol.Write + ":" + in.IdempotencyKey
			case req.Invocation.ExecutionKey != "":
				idem = "exec:" + req.Invocation.ExecutionKey
			}
			m, err := svc.Remember(ctx, RememberRequest{
				ActorUserID: req.Principal.UserID, ChatID: req.Invocation.ChatID, ThreadID: req.Invocation.ThreadID,
				RunID: req.Invocation.RunID, Source: SourceTool, Scope: Scope(in.Scope), RepoKey: in.RepoKey,
				Namespace: pol.Write, Namespaces: pol.Read, Kind: kind, Subject: in.Subject, Body: in.Body,
				Tags: in.Tags, Key: in.Key, ExpiresAt: in.ExpiresAt, IdempotencyKey: idem,
				Untrusted: in.Untrusted || unattendedRun(req),
			})
			if err != nil {
				return nil, actionError(err)
			}
			f := toStepFact(m)
			return result(f, fmt.Sprintf("Memory: kept %q in %s (%s)", m.Subject, m.Namespace, m.Status))
		}),
	}
}

// authorizeStep is the generic memory actions' gate: a trusted root trigger,
// as consolidation's, and the run's chat, whose visibility ScopeFor reads.
func authorizeStep(ctx context.Context, svc Service, req *serveraction.Request) error {
	if err := trustedRun(req); err != nil {
		return err
	}
	if req.Invocation.ChatID == "" {
		return serveraction.Errorf(serveraction.CodeFailedPrecondition, "%s needs the run's chat", req.Name)
	}
	_, err := stepScope(ctx, svc, req)
	return err
}

// stepScope is the run's memory scope. A memory step in an end user's run
// fails with the reason rather than answering with no facts.
func stepScope(ctx context.Context, svc Service, req *serveraction.Request) (ReadScope, error) {
	scope, err := svc.ScopeFor(ctx, ScopeRequest{ActorUserID: req.Principal.UserID, ChatID: req.Invocation.ChatID})
	if err != nil {
		return ReadScope{}, actionError(err)
	}
	if scope.EndUser() {
		return ReadScope{}, serveraction.Errorf(serveraction.CodePermissionDenied,
			"%s is not available in an end user's run: it has no shared memory", req.Name)
	}
	return scope, nil
}

// unattendedRun is a run no person is behind (a schedule): what it keeps is
// an unconfirmed fact, as the remember tool's is in such a run.
func unattendedRun(req *serveraction.Request) bool {
	return req.Principal.Automation != "" || core.TriggerEventKind(req.Provenance.Trigger).Unattended()
}

// runPolicy is the run's resolved memory policy, general when it has none
// or the runtime's record does not resolve.
func runPolicy(req *serveraction.Request) Policy {
	if m := req.Invocation.Memory; m != nil {
		if pol, err := ResolvePolicy(PolicySpec{Read: m.Read, Write: m.Write}); err == nil {
			return pol
		}
	}
	return DefaultPolicy()
}

type recallParams struct {
	Query      string   `json:"query"`
	Kinds      []string `json:"kinds"`
	Tags       []string `json:"tags"`
	Key        string   `json:"key"`
	Namespaces []string `json:"namespaces"`
	Limit      int      `json:"limit"`
}

type rememberParams struct {
	Subject        string     `json:"subject"`
	Body           string     `json:"body"`
	Kind           string     `json:"kind"`
	Scope          string     `json:"scope"`
	RepoKey        string     `json:"repo_key"`
	Tags           []string   `json:"tags"`
	Key            string     `json:"key"`
	ExpiresAt      *time.Time `json:"expires_at"`
	IdempotencyKey string     `json:"idempotency_key"`
	Untrusted      bool       `json:"untrusted"`
}

// stepFact is a fact as a workflow step reads it (nodes.<id>.data).
type stepFact struct {
	ID        string     `json:"id"`
	Namespace string     `json:"namespace"`
	Scope     Scope      `json:"scope"`
	Kind      Kind       `json:"kind"`
	Subject   string     `json:"subject"`
	Body      string     `json:"body"`
	Tags      []string   `json:"tags"`
	Status    Status     `json:"status"`
	Untrusted bool       `json:"untrusted"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// recallOutput is recall's data: the facts, best first, and the first of
// them (fact) for a step that reads one value, such as a keyed recall.
type recallOutput struct {
	Facts []stepFact `json:"facts"`
	Fact  *stepFact  `json:"fact,omitempty"`
}

func toStepFact(m *Memory) stepFact {
	tags := m.Tags
	if tags == nil {
		tags = []string{}
	}
	return stepFact{ID: m.ID, Namespace: m.Namespace, Scope: m.Scope, Kind: m.Kind, Subject: m.Subject, Body: m.Body,
		Tags: tags, Status: m.Status, Untrusted: m.Untrusted, CreatedAt: m.CreatedAt, ExpiresAt: m.ExpiresAt}
}

// authorizeConsolidation checks the destination as well as the trigger: source
// thread isolation cannot protect personal data published into a shared run.
//
// off reports that the owner's memory is switched off. The action then answers
// the skip itself and does not call the service: the chat was not checked, so
// a setting turned back on meanwhile must not return memory into it.
func authorizeConsolidation(ctx context.Context, svc Service, req *serveraction.Request) (off bool, err error) {
	if err := trustedRun(req); err != nil {
		return false, err
	}
	if req.Principal.ActingIdentity != "" || req.Invocation.ChatID == "" {
		return false, serveraction.Errorf(serveraction.CodePermissionDenied, "memory consolidation requires an owner-private chat")
	}
	scope, err := stepScope(ctx, svc, req)
	if err != nil {
		return false, err
	}
	if scope.Check() == nil && scope.Empty() {
		return true, nil
	}
	if scope.Check() != nil || !scope.Personal() {
		return false, serveraction.Errorf(serveraction.CodePermissionDenied, "memory consolidation requires an owner-private chat")
	}
	return false, nil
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
