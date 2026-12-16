// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/actingidentity"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/waits"
)

var waitTools = []string{ToolWaitFor, ToolListWaits, ToolCancelWait}

// waitCtx is a tool context of chat-1's thread, for the tool call toolu_1.
func waitToolCtx(ctx context.Context, thread string) *rctx.ToolContext {
	ctx = context.WithValue(ctx, ctxkeys.ToolCallContextKey, &ctxkeys.ToolCallContext{CurrentToolCallID: "toolu_1"})
	return rctx.NewToolContext(ctx, "chat-1", thread, nil, nil)
}

// waitService is waits.Service over an in-memory store, chat-1 owned by
// user-1, with a main thread ("main-1") and a sub-agent ("sub-1").
func waitService(t *testing.T) (waits.Service, *memWaits) {
	t.Helper()
	mem := &memWaits{}
	org := "org-1"
	svc, err := waits.New(waits.Deps{
		Store: mem,
		Chats: &waits.MockChats{GetChatFunc: func(_ context.Context, id string) (*core.Chat, error) {
			return &core.Chat{ID: id, UserID: "user-1", OrgID: &org}, nil
		}},
		Threads: &waits.MockThreads{GetThreadFunc: func(_ context.Context, id string) (*core.Thread, error) {
			parent := "main-1"
			switch id {
			case "main-1":
				return &core.Thread{ID: id, ChatID: "chat-1", Origin: core.ThreadOriginMain}, nil
			case "sub-1":
				return &core.Thread{ID: id, ChatID: "chat-1", Origin: core.ThreadOriginSpawn, ParentThreadID: &parent}, nil
			}
			return nil, nil
		}},
		// Time conditions need no GitHub read; a GitHub one would fail the
		// test with MockNotSet.
		GitHub: &waits.MockGitHubReader{},
		NewID:  func() string { return "w_1" },
	})
	require.NoError(t, err)
	return svc, mem
}

// memWaits is the waits table in memory, enough for registration.
type memWaits struct {
	mu    sync.Mutex
	waits []*core.Wait
}

func (m *memWaits) AdmitWait(_ context.Context, w *core.Wait, _ []core.WaitWatch, _ core.WaitCaps) (core.WaitAdmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := *w
	m.waits = append(m.waits, &stored)
	return core.WaitAdmission{Wait: &stored, Created: true}, nil
}

func (m *memWaits) GetWaitByToolCall(_ context.Context, chatID, toolCallID string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.waits {
		if w.ChatID == chatID && w.ToolCallID == toolCallID {
			return w, nil
		}
	}
	return nil, nil
}

func (m *memWaits) GetWait(_ context.Context, id string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.waits {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, nil
}

func (m *memWaits) ListWaits(_ context.Context, f core.WaitListFilter) ([]*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*core.Wait
	for _, w := range m.waits {
		if w.ChatID == f.ChatID && (len(f.States) == 0 || slices.Contains(f.States, w.State)) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (m *memWaits) CancelWait(_ context.Context, id, _, _ string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.waits {
		if w.ID == id && w.State == core.WaitOpen {
			w.State, w.Outcome = core.WaitCancelled, core.WaitOutcomeCancelled
			return w, nil
		}
	}
	return nil, nil
}

func runWaitFor(t *testing.T, svc WaitService, tc *rctx.ToolContext, params WaitForParams) (ToolResponse, WaitForOutput) {
	t.Helper()
	resp, err := (&waitForTool{waits: svc}).Execute(tc, params)
	require.NoError(t, err)
	var out WaitForOutput
	if !resp.IsError {
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &out), resp.Content)
		assert.JSONEq(t, resp.Content, resp.Metadata, "the metadata is the result the model reads")
	}
	return resp, out
}

func TestWaitTools_RegisteredOnTheServerBehindTheGate(t *testing.T) {
	t.Parallel()
	registered := map[string]ToolDefinition{}
	for _, def := range GetToolRegistry() {
		registered[def.Name] = def
	}
	factory := NewToolsFactory(nil)
	for _, name := range waitTools {
		def, ok := registered[name]
		require.True(t, ok, "%s missing from GetToolRegistry()", name)
		assert.Equal(t, PlacementServer, def.Placement, "%s reads the database and GitHub, never the machine", name)
		assert.False(t, def.Preemptable, "%s returns at once", name)
		assert.Contains(t, names.AllToolNames, name, "a workflow may name %s", name)
		f, gated := FeatureGate(name)
		assert.True(t, gated, "%s is feature-gated", name)
		assert.Equal(t, featuregate.Wait, f)
		catalogFeature, catalogGated := toolcatalog.FeatureGated(name)
		assert.True(t, catalogGated, "toolcatalog's generated copy gates %s", name)
		assert.Equal(t, string(featuregate.Wait), catalogFeature)
		assert.Equal(t, PermissionMutating, MinimumPermissionForTool(name), "the base tier may wait")
		assert.Empty(t, UnattendedWithholding(name), "an unattended run may wait (an automation waiting on its PR)")

		tool := factory.GetToolByName(name, nil)
		require.NotNil(t, tool, "factory.GetToolByName(%q)", name)
		assert.Equal(t, name, tool.Name())
	}
	// Preloaded for the coding agent once the gate is on (owner,
	// 2026-12-16): no load_tool step between the agent and not polling.
	assert.Contains(t, registered[ToolWaitFor].Tags, TagCodingDefault)
	assert.Contains(t, registered[ToolWaitFor].Tags, TagCodingCore)
	assert.Contains(t, registered[ToolListWaits].Tags, TagReadOnly)
	assert.NotContains(t, registered[ToolCancelWait].Tags, TagReadOnly)
}

func TestWaitFor_DescriptionSteersAwayFromPolling(t *testing.T) {
	t.Parallel()
	desc := NewToolsFactory(nil).WaitFor().Description()
	for _, want := range []string{
		"INSTEAD of polling", "sleep", "shell_wait", "sub-agent", "END YOUR TURN", "<wait_result>",
		`"until": "merged"`, `"kind": "github.tag_contains"`, "release.contains",
	} {
		assert.Contains(t, desc, want)
	}
}

func TestWaitFor_Schema(t *testing.T) {
	t.Parallel()
	schema := NewToolsFactory(nil).WaitFor().ParamSchema()
	require.NotNil(t, schema)
	raw, err := json.Marshal(schema)
	require.NoError(t, err)
	var doc struct {
		Required   []string `json:"required"`
		Properties struct {
			Conditions struct {
				Items struct {
					Required   []string `json:"required"`
					Properties map[string]struct {
						Enum []string `json:"enum"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"conditions"`
			Mode struct {
				Enum []string `json:"enum"`
			} `json:"mode"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc), string(raw))
	assert.ElementsMatch(t, []string{"conditions", "timeout"}, doc.Required)
	assert.Equal(t, []string{"any", "all"}, doc.Properties.Mode.Enum)
	item := doc.Properties.Conditions.Items
	assert.Equal(t, []string{"kind"}, item.Required)
	assert.ElementsMatch(t,
		[]string{waits.KindGitHubPR, waits.KindGitHubChecks, waits.KindGitHubPush, waits.KindGitHubTagContains, waits.KindTimeAt, waits.KindTimeAfter},
		item.Properties["kind"].Enum, "release.contains is not offered until it is supported")
	for _, field := range []string{"repo", "number", "until", "label", "review_state", "ref", "sha", "pr", "conclusion", "commit", "tag", "at", "duration"} {
		assert.Contains(t, item.Properties, field)
	}
	assert.NotContains(t, string(raw), `"$ref"`)
}

func TestWaitFor_ParksTheMainAgent(t *testing.T) {
	t.Parallel()
	svc, mem := waitService(t)
	resp, out := runWaitFor(t, svc, waitToolCtx(context.Background(), "main-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}},
		Timeout:    "1d",
		ResumeNote: "Re-run the migration test.",
	})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, "w_1", out.WaitID)
	assert.Equal(t, "open", out.State)
	assert.Equal(t, "any", out.Mode)
	assert.NotEmpty(t, out.Deadline)
	require.Len(t, out.Conditions, 1)
	assert.Contains(t, out.Conditions[0].Summary, "until ")
	assert.False(t, out.Conditions[0].Met)
	assert.Contains(t, string(out.Conditions[0].Condition), "timeAt", "the stored, normalized condition: time.after became time.at")
	assert.Contains(t, out.Message, "End your turn now")
	assert.Contains(t, out.Message, "Do not poll")
	require.Len(t, mem.waits, 1)
	assert.Equal(t, "toolu_1", mem.waits[0].ToolCallID)
	assert.Equal(t, "main-1", mem.waits[0].ThreadID)

	// A retried call (an activity retry) gets the same wait back.
	resp, again := runWaitFor(t, svc, waitToolCtx(context.Background(), "main-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}},
		Timeout:    "1d",
	})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, "w_1", again.WaitID)
	assert.Contains(t, again.Message, "already registered")
	assert.Len(t, mem.waits, 1)
}

func TestWaitFor_AlreadyMetReturnsAtOnce(t *testing.T) {
	t.Parallel()
	svc, mem := waitService(t)
	resp, out := runWaitFor(t, svc, waitToolCtx(context.Background(), "main-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindTimeAt, At: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}},
		Timeout:    "1h",
	})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, "met", out.State)
	assert.Empty(t, out.WaitID)
	require.Len(t, out.Met, 1)
	assert.True(t, out.Met[0].Met)
	assert.Contains(t, out.Message, "Continue")
	assert.Empty(t, mem.waits, "nothing to wait for, nothing stored")
}

func TestWaitFor_SubAgentIsRefused(t *testing.T) {
	t.Parallel()
	svc, mem := waitService(t)
	resp, _ := runWaitFor(t, svc, waitToolCtx(context.Background(), "sub-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}},
		Timeout:    "1d",
	})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "only the chat's main agent can wait")
	assert.Contains(t, resp.Content, "report back")
	assert.Empty(t, mem.waits)
}

func TestWaitFor_ValidationRefusalsReachTheModel(t *testing.T) {
	t.Parallel()
	svc, _ := waitService(t)
	for name, tc := range map[string]struct {
		params WaitForParams
		want   string
	}{
		"no timeout":    {WaitForParams{Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}}}, "timeout is required"},
		"no conditions": {WaitForParams{Timeout: "1d"}, "at least one condition"},
		"unknown kind":  {WaitForParams{Conditions: []WaitForCondition{{Kind: "github.issue"}}, Timeout: "1d"}, "unknown kind"},
		"bad mode":      {WaitForParams{Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}}, Mode: "most", Timeout: "1d"}, `mode must be "any" or "all"`},
	} {
		t.Run(name, func(t *testing.T) {
			resp, _ := runWaitFor(t, svc, waitToolCtx(context.Background(), "main-1"), tc.params)
			require.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "Could not wait: ")
			assert.Contains(t, resp.Content, tc.want)
		})
	}
}

// fakeWaits records what the tools ask waits.Service.
type fakeWaits struct {
	create    waits.CreateInput
	createErr error
	list      core.WaitListFilter
	listed    []*core.Wait
	cancel    waits.CancelInput
	cancelErr error
}

func (f *fakeWaits) Create(_ context.Context, in waits.CreateInput) (*waits.CreateResult, error) {
	f.create = in
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &waits.CreateResult{Wait: &core.Wait{ID: "w_9", State: core.WaitOpen}, Created: true, Mode: core.WaitModeAny}, nil
}

func (f *fakeWaits) Cancel(_ context.Context, in waits.CancelInput) (*core.Wait, error) {
	f.cancel = in
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	return &core.Wait{ID: in.WaitID, State: core.WaitCancelled}, nil
}

func (f *fakeWaits) List(_ context.Context, filter core.WaitListFilter) ([]*core.Wait, error) {
	f.list = filter
	return f.listed, nil
}

// The run's acting identity and unattended flag are the server's, from the
// run's context, never the model's: the resumed run is restored to them.
func TestWaitFor_CarriesTheRunsIdentity(t *testing.T) {
	t.Parallel()
	ctx := actingidentity.With(context.Background(), actingidentity.Identity{Kind: actingidentity.App, Automation: "pr-bot"})
	ctx = automationpolicy.WithExecution(ctx, automationpolicy.Execution{Unattended: true})
	fake := &fakeWaits{}
	resp, out := runWaitFor(t, fake, waitToolCtx(ctx, "main-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindGitHubPR, Repo: "acme/api", Number: 12, Until: "merged"}},
		Timeout:    "3d",
	})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, "w_9", out.WaitID)
	assert.Equal(t, waits.CreateInput{
		ChatID: "chat-1", ThreadID: "main-1", ToolCallID: "toolu_1",
		Request: waits.Request{
			Conditions: []waits.Condition{{Kind: waits.KindGitHubPR, Repo: "acme/api", Number: 12, Until: "merged"}},
			Timeout:    "3d",
		},
		ActingIdentity: actingidentity.App, Automation: "pr-bot", Unattended: true,
	}, fake.create)
}

func TestWaitFor_InternalErrorsAreNotLeaked(t *testing.T) {
	t.Parallel()
	fake := &fakeWaits{createErr: svcerr.WithCause(svcerr.Internal("failed to store the wait"), assert.AnError)}
	resp, _ := runWaitFor(t, fake, waitToolCtx(context.Background(), "main-1"), WaitForParams{Timeout: "1d"})
	require.True(t, resp.IsError)
	assert.Equal(t, "Could not wait: an internal error. Try again shortly.", resp.Content)

	fake = &fakeWaits{createErr: svcerr.ResourceExhausted("this chat already has 5 open waits")}
	resp, _ = runWaitFor(t, fake, waitToolCtx(context.Background(), "main-1"), WaitForParams{Timeout: "1d"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "this chat already has 5 open waits")
}

func TestWaitTools_UnavailableWithoutTheService(t *testing.T) {
	t.Parallel()
	factory := NewToolsFactory(&ToolsOptions{})
	tc := waitToolCtx(context.Background(), "main-1")
	for _, call := range []struct {
		name  string
		input string
	}{
		{ToolWaitFor, `{"conditions":[{"kind":"time.after","duration":"1h"}],"timeout":"2h"}`},
		{ToolListWaits, `{}`},
		{ToolCancelWait, `{"wait_id":"w_1"}`},
	} {
		resp, err := factory.GetToolByName(call.name, nil).Run(tc, ToolCall{ID: "toolu_1", Name: call.name, Input: call.input})
		require.NoError(t, err)
		assert.True(t, resp.IsError, call.name)
		assert.Contains(t, resp.Content, waitsUnavailable, call.name)
	}
}

func TestListWaits_ThisChatsOpenWaitsByDefault(t *testing.T) {
	t.Parallel()
	svc, _ := waitService(t)
	_, parked := runWaitFor(t, svc, waitToolCtx(context.Background(), "main-1"), WaitForParams{
		Conditions: []WaitForCondition{{Kind: waits.KindTimeAfter, Duration: "2h"}},
		Timeout:    "1d",
		ResumeNote: "Ship it.",
	})
	require.Equal(t, "open", parked.State)

	list := func(state string) ListWaitsOutput {
		resp, err := (&listWaitsTool{waits: svc}).Execute(waitToolCtx(context.Background(), "main-1"), ListWaitsParams{State: state})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
		var out ListWaitsOutput
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &out))
		return out
	}
	open := list("")
	require.Len(t, open.Waits, 1)
	w := open.Waits[0]
	assert.Equal(t, "w_1", w.WaitID)
	assert.Equal(t, "open", w.State)
	assert.Empty(t, w.Outcome)
	assert.Equal(t, "Ship it.", w.ResumeNote)
	require.Len(t, w.Conditions, 1)
	assert.Contains(t, w.Conditions[0].Summary, "until ")

	cancel, err := (&cancelWaitTool{waits: svc}).Execute(waitToolCtx(context.Background(), "main-1"), CancelWaitParams{WaitID: "w_1", Reason: "not needed"})
	require.NoError(t, err)
	require.False(t, cancel.IsError, cancel.Content)
	var cancelled CancelWaitOutput
	require.NoError(t, json.Unmarshal([]byte(cancel.Content), &cancelled))
	assert.Equal(t, CancelWaitOutput{WaitID: "w_1", State: "cancelled", Message: "Cancelled. No <wait_result> will arrive for it."}, cancelled)

	assert.Empty(t, list("open").Waits)
	all := list("all")
	require.Len(t, all.Waits, 1)
	assert.Equal(t, "cancelled", all.Waits[0].State)
	assert.Equal(t, "cancelled", all.Waits[0].Outcome)

	resp, err := (&listWaitsTool{waits: svc}).Execute(waitToolCtx(context.Background(), "main-1"), ListWaitsParams{State: "closed"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
}

func TestCancelWait_OnlyThisChatsWaits(t *testing.T) {
	t.Parallel()
	fake := &fakeWaits{cancelErr: svcerr.NotFound("wait")}
	resp, err := (&cancelWaitTool{waits: fake}).Execute(waitToolCtx(context.Background(), "main-1"), CancelWaitParams{WaitID: " w_other ", Reason: "done"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "This chat has no wait w_other")
	assert.Equal(t, waits.CancelInput{WaitID: "w_other", ChatID: "chat-1", By: "agent", Reason: "done"}, fake.cancel,
		"scoped to the calling chat, cancelled as the agent")

	fake = &fakeWaits{cancelErr: svcerr.FailedPrecondition("wait w_1 is no longer open")}
	resp, err = (&cancelWaitTool{waits: fake}).Execute(waitToolCtx(context.Background(), "main-1"), CancelWaitParams{WaitID: "w_1"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "no longer open")

	resp, err = (&cancelWaitTool{waits: fake}).Execute(waitToolCtx(context.Background(), "main-1"), CancelWaitParams{})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "wait_id is required")
}

// codingDefaultCaps resolves a coding agent's turn: tag:coding:default
// preloaded, anything loadable, with entitled as the owner's entitlements.
func codingDefaultCaps(t *testing.T, entitled map[string]bool, grants ...string) *Capabilities {
	t.Helper()
	preloaded := ExpandToolFilter([]string{"tag:" + string(TagCodingDefault)}, nil)
	return ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess(preloaded, []string{LoadableWildcard}, nil),
		Permission:       PermissionMutating,
		Grants:           grants,
		EntitledFeatures: entitled,
	})
}

// Off by default: with the gate off the wait tools do not exist, even for a
// declaration whose tag names wait_for.
func TestWaitTools_GateOffNotOffered(t *testing.T) {
	t.Parallel()
	for name, entitled := range map[string]map[string]bool{
		"no entitlements": nil,
		"another feature": {string(featuregate.GTM): true},
		"named false":     {string(featuregate.Wait): false},
	} {
		t.Run(name, func(t *testing.T) {
			caps := codingDefaultCaps(t, entitled)
			require.True(t, caps.Offers(ToolView), "the rest of coding:default is offered")
			for _, tool := range waitTools {
				assert.False(t, caps.Offers(tool), "%s is not offered", tool)
				assert.False(t, caps.CanLoad(tool), "%s is not loadable", tool)
				assert.NotContains(t, caps.Deferred(), tool)
			}
		})
	}
	assert.Contains(t, ReachedGatedFeatures(ResolveToolAccess([]string{ToolWaitFor}, nil, nil)), featuregate.Wait,
		"a declaration that reaches wait_for asks the gate")
}

// Entitled: the coding agent starts with wait_for, and list_waits and
// cancel_wait come with it (structural grants), never without it.
func TestWaitTools_EntitledOfferedWithTheirStructuralGrants(t *testing.T) {
	t.Parallel()
	entitled := map[string]bool{string(featuregate.Wait): true}
	caps := codingDefaultCaps(t, entitled)
	for _, tool := range waitTools {
		assert.True(t, caps.Offers(tool), "%s is offered", tool)
	}

	// A declaration that does not preload wait_for gets neither companion…
	view := ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess([]string{ToolView}, []string{LoadableWildcard}, nil),
		Permission:       PermissionMutating,
		EntitledFeatures: entitled,
	})
	assert.False(t, view.Offers(ToolWaitFor))
	assert.True(t, view.CanLoad(ToolWaitFor))
	assert.False(t, view.Offers(ToolListWaits))
	assert.False(t, view.Offers(ToolCancelWait))

	// …until load_tool grants it.
	granted := ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess([]string{ToolView}, []string{LoadableWildcard}, nil),
		Permission:       PermissionMutating,
		Grants:           []string{ToolWaitFor},
		EntitledFeatures: entitled,
	})
	assert.True(t, granted.Offers(ToolWaitFor))
	assert.True(t, granted.Offers(ToolListWaits))
	assert.True(t, granted.Offers(ToolCancelWait))
}
