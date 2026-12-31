// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// chatOnlyStore is the tool-execution store reduced to the one read
// gatedToolCapabilities makes.
type chatOnlyStore struct {
	ExecuteToolsStore
	chat *db.Chat
	err  error
}

func (s chatOnlyStore) GetChat(context.Context, string) (*db.Chat, error) { return s.chat, s.err }

// A node naming a feature-gated tool (record_gtm_reply, GTM-gated and
// node-exposed by its own opt-in) runs it only for an owner the gate
// entitles in the run's org: the set offers it then, and refuses it, with
// its reason, on every other answer. A tool that is not gated runs with no
// set, as before.
func TestInvokeTool_NodeExposedGatedToolRunsOnlyBehindTheGateCheck(t *testing.T) {
	gated := tools.ToolRecordGtmReply
	require.True(t, tools.IsNodeExposedTool(gated))
	_, isGated := tools.FeatureGate(gated)
	require.True(t, isGated)
	activity := func(gate featuregate.Gate, store chatOnlyStore) *InvokeToolActivity {
		a := &InvokeToolActivity{executeTools: &ExecuteToolsActivity{repo: store}}
		if gate != nil {
			a.WithFeatureGate(gate)
		}
		return a
	}
	asked := 0
	allow := &featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, userID, orgID string) (bool, error) {
		asked++
		return f == featuregate.GTM && userID == entitlementOwner && orgID == entitlementOrg, nil
	}}
	chat := chatOnlyStore{chat: entitlementChat()}
	call := message.ToolCall{Name: gated}

	t.Run("entitled: the set offers the tool and nothing else", func(t *testing.T) {
		a := activity(allow, chat)
		caps, err := a.gatedToolCapabilities(context.Background(), "chat-1", gated)
		require.NoError(t, err)
		require.NotNil(t, caps)
		assert.True(t, caps.Offers(gated))
		assert.False(t, caps.Offers(tools.ShellToolName))
		assert.Empty(t, capabilityRefusal(caps, call))

		_, err = a.gatedToolCapabilities(context.Background(), "chat-1", gated)
		require.NoError(t, err)
		assert.Equal(t, 1, asked, "the answer is cached")
	})

	refusedBy := map[string]*InvokeToolActivity{
		"no gate wired": activity(nil, chat),
		"the gate says no": activity(&featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
			return false, nil
		}}, chat),
		"the gate fails": activity(&featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
			return false, errors.New("control plane down")
		}}, chat),
		"a chat with no org": activity(allow, chatOnlyStore{chat: &db.Chat{ID: "chat-1", UserID: entitlementOwner}}),
	}
	for name, a := range refusedBy {
		t.Run("not entitled, fails closed: "+name, func(t *testing.T) {
			caps, err := a.gatedToolCapabilities(context.Background(), "chat-1", gated)
			require.NoError(t, err)
			require.NotNil(t, caps, "a gated tool never runs with no set")
			assert.False(t, caps.Offers(gated))
			assert.NotEmpty(t, capabilityRefusal(caps, call), "the call is refused with the set's reason")
			assert.True(t, caps.HidesTool(gated), "and the executor finds no such tool")
		})
	}

	t.Run("a chat that cannot be read is an error, nothing runs", func(t *testing.T) {
		_, err := activity(allow, chatOnlyStore{err: errors.New("db down")}).gatedToolCapabilities(context.Background(), "chat-1", gated)
		require.Error(t, err)
	})

	t.Run("a tool that is not gated runs with no set, as before", func(t *testing.T) {
		caps, err := activity(allow, chat).gatedToolCapabilities(context.Background(), "chat-1", tools.ToolGenerateImage)
		require.NoError(t, err)
		assert.Nil(t, caps)
	})
}

// gateSeeingExecutor is a tool executor that records, per call, whether the
// capability set the call carries hides its tool: the check the real
// executor makes (toolexec's LocalToolExecutor answers TOOL_NOT_FOUND).
type gateSeeingExecutor struct {
	mu     sync.Mutex
	hidden map[string]bool
}

func (e *gateSeeingExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hides := tools.CapabilitiesFrom(ctx).HidesTool(req.ToolName)
	e.hidden[req.ToolName] = hides
	if hides {
		return &toolexec.ToolResult{IsError: true, Content: "Tool '" + req.ToolName + "' not found"}, nil
	}
	return &toolexec.ToolResult{Success: true, Content: "recorded"}, nil
}

func (e *gateSeeingExecutor) Close() error { return nil }

// The same through Execute, the node's real path, against a real chat in an
// org: entitled, the tool reaches the executor with a set that does not hide
// it; not entitled, the executor finds no such tool and the node's output is
// an error, and nothing ran.
func TestInvokeTool_NodeExposedGatedToolExecutesOnlyWhenEntitled(t *testing.T) {
	testkit.Slow(t, "runs the invoke_tool activity against pgtest's Postgres")
	gated := tools.ToolRecordGtmReply
	run := func(t *testing.T, entitled bool) (*reliantv1.InvokeToolOutput, *gateSeeingExecutor) {
		h, chatID := newValidationChat(t)
		_, err := h.sqlDB.ExecContext(context.Background(), `UPDATE chats SET org_id = $1 WHERE id = $2`, entitlementOrg, chatID)
		require.NoError(t, err)
		executor := &gateSeeingExecutor{hidden: map[string]bool{}}
		a := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{Store: catalogpintest.Repo(t, h.Repo()), Triggers: NewTriggerReads(h.Repo().ORM()), Rows: workspaceRowsOf(h.Repo()), ToolCalls: toolCallsOf(h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(h.Repo().ORM())}).
			WithFeatureGate(&featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, orgID string) (bool, error) {
				return entitled && f == featuregate.GTM && orgID == entitlementOrg, nil
			}})
		var out reliantv1.InvokeToolOutput
		require.NoError(t, h.ExecuteActivity(a.Execute, ActivityInput{
			Runtime: RuntimeContext{ChatID: chatID, Thread: "0", WorkflowID: "run-1", StepID: "record"},
			Node: &reliantv1.Node{Id: "record", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: gated}},
				Params: map[string]*structpb.Value{
					"message_id": structpb.NewStringValue("18c2f0a1b2c3d4e5"),
					"thread_id":  structpb.NewStringValue("18c2f0a1b2c3d4e0"),
				},
			}}},
		}, &out))
		return &out, executor
	}

	t.Run("entitled: the tool runs", func(t *testing.T) {
		out, executor := run(t, true)
		assert.False(t, out.GetIsError(), out.GetContent())
		hidden, reached := executor.hidden[gated]
		require.True(t, reached, "the call reaches the executor")
		assert.False(t, hidden, "with a set that entitles the tool")
	})
	t.Run("not entitled: the tool is not found and nothing runs", func(t *testing.T) {
		out, executor := run(t, false)
		assert.True(t, out.GetIsError())
		assert.NotContains(t, out.GetContent(), "recorded")
		if hidden, reached := executor.hidden[gated]; reached {
			assert.True(t, hidden, "the executor finds no such tool")
		}
	})
}
