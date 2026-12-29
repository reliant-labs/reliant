// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/machinepreflight"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// launchesOf is attendanceStore with each chat's launch event, of its
// LaunchKind.
type launchesOf struct {
	*attendanceStore
	kind string
}

func (l launchesOf) GetTriggerEventByChatID(context.Context, string) (*core.TriggerEvent, error) {
	return &core.TriggerEvent{Kind: core.TriggerEventKind(l.kind)}, nil
}

type wakeTokens map[string]string // by daemon

func (w wakeTokens) GetAutomationToken(_ context.Context, _, daemonID string) (string, error) {
	if token, ok := w[daemonID]; ok {
		return token, nil
	}
	return "", svcerr.NotFound("automation token")
}

// What a run wakes its machine with, while another run of the same owner left
// a session in this process: a trigger's run the token made for it, then the
// session it holds; a run it started, or one started through the API, only the
// session it holds; and the one in the process only once the owner has written.
func TestWakeCredentialByWhoIsBehindTheRun(t *testing.T) {
	scheduled := string(core.TriggerEventKindSchedule)
	started := string(core.TriggerEventKindAgentStartRun)
	written := map[string]time.Time{"c": time.Now()}
	for name, tc := range map[string]struct {
		kind      string
		store     *attendanceStore
		own       string // the session the run holds
		want      string // on the machine a token is stored for
		elsewhere string // on another
		launched  bool
	}{
		"a trigger's run":                     {scheduled, &attendanceStore{}, "", "stored", "", true},
		"a trigger's run with a session":      {scheduled, &attendanceStore{}, "its-own", "stored", "its-own", true},
		"a trigger's chat the owner wrote in": {scheduled, &attendanceStore{turns: written}, "", "left-by-another-run", "left-by-another-run", true},
		"a run a trigger's run started": {started, &attendanceStore{
			chats: map[string]*db.Chat{"root": chatOf("root", scheduled, nil)}, parents: map[string]string{"c": "root"},
		}, "", "", "", false},
		"a run started through the API":                {started, &attendanceStore{}, "", "", "", false},
		"a run started through the API with a session": {started, &attendanceStore{}, "its-own", "its-own", "its-own", false},
		"a person's chat":                              {string(core.TriggerEventKindChatStart), &attendanceStore{}, "", "left-by-another-run", "left-by-another-run", false},
	} {
		t.Run(name, func(t *testing.T) {
			chat := chatOf("c", tc.kind, nil)
			chat.UserID = uuid.NewString()
			auth.SetUserJWT(chat.UserID, "left-by-another-run")
			t.Cleanup(func() { auth.SetUserJWT(chat.UserID, "") })
			creds := automationcred.New(automationcred.Deps{Keys: wakeTokens{"d1": "stored"}})

			ctx, launched := withWakeSession(context.Background(), tc.store, launchesOf{tc.store, tc.kind}, chat, tc.own)
			require.Equal(t, tc.launched, launched)
			for daemon, want := range map[string]string{"d1": tc.want, "d2": tc.elsewhere} {
				got, err := creds.BearerFor(ctx, chat.UserID, daemon)
				require.NoError(t, err)
				require.Equal(t, want, got, daemon)
			}
		})
	}
}

// leftSessionFixture is a chat a schedule launched, whose owner has a session
// another run left in this process.
type leftSessionFixture struct {
	h            *IdempotencyTestHelper
	chatID, user string
}

func newLeftSessionFixture(t *testing.T) leftSessionFixture {
	t.Helper()
	h, chatID := newValidationChat(t)
	return leaveSessionIn(t, h, chatID)
}

// leaveSessionIn makes h's chat such a chat.
func leaveSessionIn(t *testing.T, h *IdempotencyTestHelper, chatID string) leftSessionFixture {
	t.Helper()
	ctx := context.Background()
	chat, err := rowreads.WithRepo(h.Repo()).GetChat(ctx, chatID)
	require.NoError(t, err)
	created, err := rowreads.Of(h.Repo()).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), UserID: chat.UserID, Kind: core.TriggerEventKindSchedule, DedupeKey: chatID,
		OccurredAt: time.Now(), Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: time.Now()})
	require.NoError(t, err)
	require.True(t, created)
	auth.SetUserJWT(chat.UserID, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(chat.UserID, "") })
	return leftSessionFixture{h: h, chatID: chatID, user: chat.UserID}
}

// sessionSeen is the owner session of the context each call reached it with.
type sessionSeen struct {
	user string
	seen []string
}

func (s *sessionSeen) note(ctx context.Context) {
	jwt, _ := auth.SessionFor(ctx, s.user)
	s.seen = append(s.seen, jwt)
}

func (s *sessionSeen) ExecuteTool(ctx context.Context, _ *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	s.note(ctx)
	return &toolexec.ToolResult{Success: true, Content: "ok"}, nil
}
func (*sessionSeen) Close() error { return nil }

func (s *sessionSeen) PrepareActivation(ctx context.Context, _, _ string, _ tools.ActivationParams) (tools.ActivationPreview, error) {
	s.note(ctx)
	return tools.ActivationPreview{Title: "t", Hash: "h"}, nil
}
func (*sessionSeen) ManageActivation(context.Context, string, string, tools.ActivationParams, string) (tools.TriggerSummary, error) {
	return tools.TriggerSummary{}, nil
}

// A tool a workflow node runs, and the preview an approval card is written
// from, act with the session the run itself carries, as an agent's call does.
func TestNodeCallAndApprovalPreviewUseTheRunsSession(t *testing.T) {
	testkit.Slow(t, "runs activities against pgtest's Postgres")
	f := newLeftSessionFixture(t)
	repo, triggers := catalogpintest.Repo(t, f.h.Repo()), NewTriggerReads(f.h.Repo().ORM())
	for _, own := range []string{"", "its-own"} {
		executor := &sessionSeen{user: f.user}
		invoke := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
			Store: repo, Triggers: triggers, Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()),
			ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM()),
		})
		var out reliantv1.InvokeToolOutput
		require.NoError(t, f.h.ExecuteActivity(invoke.Execute, ActivityInput{
			Runtime: RuntimeContext{ChatID: f.chatID, Thread: f.chatID, WorkflowID: "run-" + own, StepID: "stop", UserJWT: own, Unattended: true},
			Node: &reliantv1.Node{Id: "stop", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.ToolStopChangeArm}},
			}}},
		}, &out))
		require.Equal(t, []string{own}, executor.seen, out.Content)

		manager := &sessionSeen{user: f.user}
		preview := NewAutomationApprovalActivity(tools.NewToolsFactory(&tools.ToolsOptions{Repo: f.h.Repo().ORM(), ActivationManager: manager})).
			WithExecutionStore(repo, triggers, workspaceRowsOf(f.h.Repo()))
		got, err := preview.Execute(context.Background(), types.AutomationApprovalInput{
			ChatID: f.chatID, Thread: f.chatID, ToolCallID: "call", ToolName: tools.ToolCreateTriggerActivation, ToolInput: `{"name":"n"}`,
			Unattended: true, UserJWT: own,
		})
		require.NoError(t, err)
		require.Empty(t, got.Refusal)
		require.Equal(t, []string{own}, manager.seen)
	}
}

// A compaction resolves its provider as the turn it repeats does: with the
// session the run doing it carries, and never the one the turn's run had.
func TestTurnAndCompactionUseTheRunsSession(t *testing.T) {
	testkit.Slow(t, "runs activities against pgtest's Postgres")
	w := newWireThread(t, "run-session")
	seen := &sessionSeen{user: leaveSessionIn(t, w.h, w.chat.ID).user}
	w.onResolve = seen.note
	for i, runs := range [][2]string{{"", ""}, {"its-own", "its-own"}, {"the-turns", ""}} {
		seen.seen = nil
		w.turn(w.turnInput(func(rtx *RuntimeContext, _ *reliantv1.CallLLMArgs) { rtx.UserJWT = runs[0] }))
		require.NotEmpty(t, seen.seen)
		for _, got := range seen.seen {
			require.Equal(t, runs[0], got, "turn")
		}

		seen.seen = nil
		_, err := w.compact(func(rtx *RuntimeContext) { rtx.UserJWT = runs[1] })
		require.NoError(t, err)
		require.Equal(t, i+1, w.windows())
		require.NotEmpty(t, seen.seen)
		for _, got := range seen.seen {
			require.Equal(t, runs[1], got, "compaction")
		}
		w.user("go on")
	}
}

// sessionWakeRouter notes the session each wake, and each command to the
// machine, is made with.
type sessionWakeRouter struct {
	*runWakeRouter
	*sessionSeen
}

func (r *sessionWakeRouter) WakeForRun(ctx context.Context, user string, sel *toolexec.DaemonSelector) (toolexec.WakeResult, error) {
	r.note(ctx)
	return r.runWakeRouter.WakeForRun(ctx, user, sel)
}

func (r *sessionWakeRouter) EnsureAwake(ctx context.Context, user string, sel *toolexec.DaemonSelector) (string, error) {
	r.note(ctx)
	return r.runWakeRouter.EnsureAwake(ctx, user, sel)
}

func (r *sessionWakeRouter) ResolveDaemonIDForSelector(ctx context.Context, _ string, sel *toolexec.DaemonSelector) (string, error) {
	r.note(ctx)
	return sel.ID, nil
}

func (r *sessionWakeRouter) SendDaemonCommandToDaemon(ctx context.Context, _, _, _ string, _ []byte, _ int32) ([]byte, error) {
	r.note(ctx)
	return []byte(`{"ok":true}`), nil
}

// Every activity that reaches the machine before the run's own calls do is
// held to the run's session too: a wake is made with it, and a check of a
// machine that is up sees none at all.
func TestMachineActivitiesUseOnlyTheRunsSession(t *testing.T) {
	testkit.Slow(t, "runs activities against pgtest's Postgres")
	f := newLeftSessionFixture(t)
	repo := rowreads.WithRepo(f.h.Repo())
	triggers, rows := NewTriggerReads(f.h.Repo().ORM()), workspaceRowsOf(f.h.Repo())
	sel := &types.DaemonSelector{ID: "d1"}
	run := func(execute, in any) {
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		env.RegisterActivity(execute)
		// A wake whose machine never attaches is an error of the check's; the
		// credential is what is asserted.
		_, _ = env.ExecuteActivity(execute, in)
	}
	for name, call := range map[string]func(*sessionWakeRouter, string){
		"preflight": func(r *sessionWakeRouter, own string) {
			run(NewPreflightDaemonCheckActivity(repo, triggers, rows, toolexec.NewRemoteExecutor(r)).Execute,
				PreflightDaemonCheckInput{ChatID: f.chatID, DaemonSelector: sel, UserJWT: own})
		},
		"resume wake": func(r *sessionWakeRouter, own string) {
			a := NewMachineResumeWakeActivity(repo, triggers, rows, toolexec.NewRemoteExecutor(r))
			a.pollInterval = 5 * time.Millisecond
			run(a.Execute, MachineResumeWakeInput{ChatID: f.chatID, DaemonSelector: sel, WaitSeconds: 5, UserJWT: own})
		},
		"machine preflight": func(r *sessionWakeRouter, _ string) {
			run(NewMachinePreflightActivity(repo, triggers, rows, r).Execute,
				MachinePreflightInput{ChatID: f.chatID, DaemonSelector: sel, Spec: machinepreflight.Spec{}.WithDefaults()})
		},
	} {
		for _, own := range []string{"", "its-own"} {
			t.Run(name+" holding "+own, func(t *testing.T) {
				r := &sessionWakeRouter{newRunWakeRouter(), &sessionSeen{user: f.user}}
				call(r, own)
				want := own
				if name == "machine preflight" {
					want = ""
				}
				require.NotEmpty(t, r.seen, "the machine was reached")
				for _, got := range r.seen {
					require.Equal(t, want, got)
				}
			})
		}
	}
}
