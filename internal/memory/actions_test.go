// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/serveraction"
)

type runAs struct {
	principal  serveraction.Principal
	provenance serveraction.Provenance
}

func (r runAs) Resolve(context.Context, serveraction.Invocation, serveraction.RunFacts) (serveraction.Principal, serveraction.Provenance, error) {
	return r.principal, r.provenance, nil
}

func memoryDispatcher(t *testing.T, svc memory.Service, trigger string) *serveraction.Dispatcher {
	t.Helper()
	if mock, ok := svc.(*memory.MockService); ok {
		w := newWorld(t)
		w.project("p", "ada", "", false, "")
		w.chat("private", "ada", "p", "", false)
		mock.ScopeForFunc = w.svc.ScopeFor
	}
	d, err := serveraction.NewDispatcher(serveraction.Config{
		Groups: serveraction.DefaultGroups(), Handlers: memory.ServerActions(svc),
		Resolver: runAs{principal: serveraction.Principal{UserID: "ada"}, provenance: serveraction.Provenance{
			WorkflowRef: "builtin://daily-brief", Source: serveraction.SourceBuiltin, Trigger: trigger}},
	})
	require.NoError(t, err)
	return d
}

// The memory actions run with the pipeline off, act for the run's owner and
// nobody a param names, and hand the batch and report back as node data.
func TestServerActionsActForTheRunOwner(t *testing.T) {
	var prep memory.PrepareConsolidationRequest
	var apply memory.ApplyConsolidationRequest
	svc := &memory.MockService{
		PrepareConsolidationFunc: func(_ context.Context, req memory.PrepareConsolidationRequest) (*memory.ConsolidationBatch, error) {
			prep = req
			return &memory.ConsolidationBatch{BatchID: "memcons:ada:2026-12-17:1", DueExpiry: 2,
				Threads: []memory.ConsolidationThread{{ThreadID: "t1", Input: "User: hi"}}, Routine: []*memory.Memory{}}, nil
		},
		ApplyConsolidationFunc: func(_ context.Context, req memory.ApplyConsolidationRequest) (*memory.ConsolidationReport, error) {
			apply = req
			return &memory.ConsolidationReport{Threads: 1, Added: 3, Expired: 2}, nil
		},
	}
	d := memoryDispatcher(t, svc, "schedule")
	ctx := context.Background()

	out := d.Dispatch(ctx, serveraction.Call{Uses: serveraction.MemoryPrepareConsolidation,
		Params: map[string]any{"local_date": "2026-12-17", "max_threads": 10}, Invocation: serveraction.Invocation{RunID: "run-9", ChatID: "private"}})
	require.Nil(t, out.Err)
	require.Equal(t, memory.PrepareConsolidationRequest{ActorUserID: "ada", RunID: "run-9", LocalDate: briefDay, MaxThreads: 10}, prep)
	require.Equal(t, "memcons:ada:2026-12-17:1", out.Result.Data["batch_id"])
	require.Equal(t, "t1", out.Result.Data["threads"].([]any)[0].(map[string]any)["thread_id"])
	require.Equal(t, "Memory: 1 chats to learn from, 2 facts due to expire", out.Result.Content)

	out = d.Dispatch(ctx, serveraction.Call{Uses: serveraction.MemoryApplyConsolidation, Invocation: serveraction.Invocation{RunID: "run-9", ChatID: "private"},
		Params: map[string]any{
			"batch_id": "memcons:ada:2026-12-17:1", "model_cost_usd": 0.02, "review_shown_on": "2026-12-17",
			"results": []any{map[string]any{"thread_id": "t1", "episode": map[string]any{"summary": "s"},
				"decisions": []any{map[string]any{"op": "add", "fact": map[string]any{"kind": "fact", "subject": "a", "body": "b"}}}}},
			"routine_facts": []any{map[string]any{"kind": "preference", "subject": "Less mail", "body": "x", "never_expires": true}},
		}})
	require.Nil(t, out.Err)
	require.Equal(t, "ada", apply.ActorUserID)
	require.Equal(t, "run-9", apply.RunID)
	require.Equal(t, "memcons:ada:2026-12-17:1", apply.BatchID)
	require.InDelta(t, 0.02, *apply.ModelCostUSD, 1e-9)
	require.Equal(t, briefDay, *apply.ReviewShownOn)
	require.Equal(t, memory.OpAdd, apply.Results[0].Decisions[0].Op)
	require.True(t, apply.RoutineFacts[0].NeverExpires)
	require.EqualValues(t, 3, out.Result.Data["added"])
	require.Equal(t, "Memory: learned 3 facts from 1 chats, retired 2 expired, flagged 0 for review", out.Result.Content)

	// No param names the actor: the schema refuses one.
	out = d.Dispatch(ctx, serveraction.Call{Uses: serveraction.MemoryApplyConsolidation, Params: map[string]any{"actor_user_id": "bob"}})
	require.NotNil(t, out.Err)
	require.Equal(t, serveraction.CodeInvalidArgument, out.Err.Code)
}

// A run an outsider's event started may neither read nor write the owner's
// memory through these actions.
func TestServerActionsRefuseUntrustedRuns(t *testing.T) {
	svc := &memory.MockService{}
	for _, trigger := range []string{"webhook", "integration"} {
		d := memoryDispatcher(t, svc, trigger)
		for _, uses := range []string{serveraction.MemoryPrepareConsolidation, serveraction.MemoryApplyConsolidation} {
			params := map[string]any{}
			if uses == serveraction.MemoryPrepareConsolidation {
				params["local_date"] = "2026-12-17"
			}
			out := d.Dispatch(context.Background(), serveraction.Call{Uses: uses, Params: params})
			require.NotNil(t, out.Err, "%s %s", trigger, uses)
			require.Equal(t, serveraction.CodePermissionDenied, out.Err.Code)
		}
	}
	require.Empty(t, svc.PrepareConsolidationCalls())
	require.Empty(t, svc.ApplyConsolidationCalls())
}

func TestServerActionsRefuseSharedDestinations(t *testing.T) {
	w := newWorld(t)
	w.project("p", "ada", "org", false, "")
	w.chat("shared", "ada", "p", "org", true)
	w.chat("granted", "ada", "p", "org", false)
	w.grant("granted", "bob", "view")
	w.chat("other-owner", "bob", "p", "org", false)
	// Real scope resolution must refuse the destination before either action
	// can return threads, routine facts, review items, or a write report.
	svc := &memory.MockService{ScopeForFunc: w.svc.ScopeFor}
	w.chat("app-private", "ada", "p", "org", false)
	for _, trigger := range []string{"manual", "schedule", "chat_start"} {
		for _, chat := range []string{"shared", "granted", "other-owner", "", "app-private"} {
			principal := serveraction.Principal{UserID: "ada"}
			if chat == "app-private" {
				principal.ActingIdentity = "app"
			}
			// Use the real scope resolver, not the mock's default private chat.
			d, err := serveraction.NewDispatcher(serveraction.Config{
				Groups: serveraction.DefaultGroups(), Handlers: memory.ServerActions(svc),
				Resolver: runAs{principal: principal, provenance: serveraction.Provenance{Trigger: trigger}},
			})
			require.NoError(t, err)
			for _, uses := range []string{serveraction.MemoryPrepareConsolidation, serveraction.MemoryApplyConsolidation} {
				params := map[string]any{}
				if uses == serveraction.MemoryPrepareConsolidation {
					params["local_date"] = "2026-12-17"
				}
				out := d.Dispatch(w.agent(), serveraction.Call{Uses: uses,
					Invocation: serveraction.Invocation{ChatID: chat}, Params: params})
				require.NotNil(t, out.Err, "%s %s %s", trigger, chat, uses)
				require.Contains(t, []string{serveraction.CodePermissionDenied, serveraction.CodeNotFound}, out.Err.Code)
				require.Nil(t, out.Result)
			}
		}
	}
	require.Empty(t, svc.PrepareConsolidationCalls())
	require.Empty(t, svc.ApplyConsolidationCalls())
}

// An owner whose memory is off is answered with the skip, not refused, and
// nothing is read or written, in a shared chat too. The trigger is still
// checked first.
func TestServerActionsAnswerMemoryOff(t *testing.T) {
	w := newWorld(t)
	w.project("p", "ada", "org", false, "")
	w.chat("private", "ada", "p", "org", false)
	w.chat("shared", "ada", "p", "org", true)
	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('ada', 'off')`)
	svc := &memory.MockService{ScopeForFunc: w.svc.ScopeFor}
	dispatch := func(trigger, chat, uses string) serveraction.Outcome {
		d, err := serveraction.NewDispatcher(serveraction.Config{
			Groups: serveraction.DefaultGroups(), Handlers: memory.ServerActions(svc),
			Resolver: runAs{principal: serveraction.Principal{UserID: "ada"}, provenance: serveraction.Provenance{Trigger: trigger}},
		})
		require.NoError(t, err)
		params := map[string]any{}
		if uses == serveraction.MemoryPrepareConsolidation {
			params["local_date"] = "2026-12-17"
		}
		return d.Dispatch(w.agent(), serveraction.Call{Uses: uses, Invocation: serveraction.Invocation{ChatID: chat}, Params: params})
	}

	for _, chat := range []string{"private", "shared"} {
		out := dispatch("schedule", chat, serveraction.MemoryPrepareConsolidation)
		require.Nil(t, out.Err, chat)
		require.Equal(t, memory.SkipMemoryOff, out.Result.Data["skip"], chat)
		require.Equal(t, "", out.Result.Data["batch_id"], chat)
		require.Empty(t, out.Result.Data["threads"], chat)
		require.Empty(t, out.Result.Data["routine"], chat)
		require.NotContains(t, out.Result.Data, "review", chat)
		require.Equal(t, "Memory: nothing to learn (memory_off)", out.Result.Content, chat)

		out = dispatch("schedule", chat, serveraction.MemoryApplyConsolidation)
		require.Nil(t, out.Err, chat)
		require.Equal(t, memory.SkipMemoryOff, out.Result.Data["skip"], chat)
		require.EqualValues(t, 0, out.Result.Data["added"], chat)
		require.Equal(t, "Memory: nothing learned (memory_off)", out.Result.Content, chat)
	}
	for _, uses := range []string{serveraction.MemoryPrepareConsolidation, serveraction.MemoryApplyConsolidation} {
		out := dispatch("webhook", "private", uses)
		require.NotNil(t, out.Err, uses)
		require.Equal(t, serveraction.CodePermissionDenied, out.Err.Code)
		require.Nil(t, out.Result)
	}
	require.Empty(t, svc.PrepareConsolidationCalls())
	require.Empty(t, svc.ApplyConsolidationCalls())
}

// A service error the author should read keeps its code and message; any
// other is internal and its cause is not recorded.
func TestServerActionsMapErrors(t *testing.T) {
	for _, tc := range []struct {
		err       error
		code, msg string
	}{
		{svcerr.PermissionDenied("the batch is another person's"), serveraction.CodePermissionDenied, "the batch is another person's"},
		{svcerr.InvalidArgument("not a consolidation batch id"), serveraction.CodeInvalidArgument, "not a consolidation batch id"},
		{memory.ErrUnavailable, serveraction.CodeUnavailable, "memory is not available on this server"},
		{errors.New("dial tcp 10.0.0.7:5432: secret-host refused"), serveraction.CodeInternal, ""},
	} {
		svc := &memory.MockService{ApplyConsolidationFunc: func(context.Context, memory.ApplyConsolidationRequest) (*memory.ConsolidationReport, error) {
			return nil, tc.err
		}}
		out := memoryDispatcher(t, svc, "schedule").Dispatch(context.Background(),
			serveraction.Call{Uses: serveraction.MemoryApplyConsolidation, Invocation: serveraction.Invocation{ChatID: "private"}, Params: map[string]any{}})
		require.NotNil(t, out.Err)
		require.Equal(t, tc.code, out.Err.Code, tc.err.Error())
		if tc.msg != "" {
			require.Equal(t, tc.msg, out.Err.Message)
		} else {
			require.NotContains(t, out.Err.Message, "secret-host")
		}
	}
}
