// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A helper writes to the sub-agent that started it with the real spawn_send,
// into the real mailbox, on the turn that uses the budget up. The sub-agent is in
// its last turn then, which asks for another helper: that is refused, and the
// message starts no further turn. The sub-agent completes, its thread's completion
// marks the message undelivered, and its parent still gets its answer. Every
// model call made is in the "spent" message and has one usage record of its own.
func TestLoopBudget_SpawnSendOnAUsedUpBudget(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID := seedGrantsChat(t, repo)
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: chatID, ChatID: chatID, WorkflowName: "agent", Thread: chatID, Status: db.Active(),
	}))
	child := v2.DeterministicWorkflowID(chatID, "tc-child")
	helper := v2.DeterministicWorkflowID(child, "tc-helper")

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(temporaltest.DeadlockDetectionTimeout)
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())

	sent := make(chan struct{})
	model := &agentsModel{sent: sent, calls: map[string]int{}}
	model.last.Add(2)
	usage := &usageRecords{}
	factory := tools.NewToolsFactory(&tools.ToolsOptions{
		Repo:                 repo.ORM(),
		SpawnTree:            store.NewToolCallExtStore(repo.ORM()),
		SpawnMailbox:         agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: noAnnouncer{}}),
		AgentMessageNotifier: envNotifier{env: env, sent: sent},
	})
	executor := toolexec.NewRemoteExecutor(nil)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(factory))
	registry := registerProduction(t, env, repo, budgetAgentYAML, &Activities{
		ToolsFactory: factory,
		ToolExecutor: workerTools{executor},
		LLMUsage:     usage,
		DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return model, nil
		},
	}, map[string]bool{"LoadPresetParams": true})
	// Completion is part of this test: the production terminal status write
	// closes the child's mailbox. The grants harness normally stubs that write.
	status, err := registry.Get("WorkflowStatus")
	require.NoError(t, err)
	env.RegisterActivityWithOptions(status, activity.RegisterOptions{Name: "WorkflowStatus", DisableAlreadyRegisteredCheck: true})
	env.RegisterActivityWithOptions(func(context.Context, types.LoadPresetParamsInput) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "LoadPresetParams"})

	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: chatID})
	env.ExecuteWorkflow(v2.DynamicWorkflow, grantsWorkflowInput(chatID, nil))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var result v2.WorkflowResult
	require.NoError(t, env.GetWorkflowResult(&result))

	assert.Equal(t, map[string]int{"parent": 2, "child": 2, "helper": 1}, model.calls)
	assert.Equal(t, "the agent has spent $0.50 of its $0.30 budget", result.Outputs["message"])

	var refusals int
	require.NoError(t, repo.ORM().Bun().QueryRowContext(ctx, `SELECT count(*) FROM message_content_blocks b JOIN messages m ON m.id = b.message_id
WHERE m.thread_id = ? AND b::text LIKE '%No sub-agent was started: the max_cost_usd budget is used up%'`, child).Scan(&refusals))
	assert.Equal(t, 1, refusals, "the sub-agent reads why its second helper was refused")

	ids, nanos := map[string]bool{}, int64(0)
	for _, rec := range usage.recs {
		ids[rec.ID] = true
		require.NotNil(t, rec.CostUSDNanos)
		nanos += *rec.CostUSDNanos
	}
	assert.Len(t, usage.recs, 5, "one record a call")
	assert.Len(t, ids, 5, "each under its own id")
	assert.EqualValues(t, 5e8, nanos)

	var unread core.AgentMessageStatus
	require.NoError(t, repo.ORM().Bun().QueryRowContext(ctx, "SELECT status FROM agent_messages WHERE from_thread_id = ? AND to_thread_id = ? AND kind = ?",
		helper, child, core.AgentMessageKindMessage).Scan(&unread))
	assert.Equal(t, core.AgentMessageStatusUndelivered, unread)
	var answer string
	require.NoError(t, repo.ORM().Bun().QueryRowContext(ctx, "SELECT body FROM agent_messages WHERE from_thread_id = ? AND to_thread_id = ? AND kind = ?",
		child, chatID, core.AgentMessageKindCompletion).Scan(&answer), "the sub-agent's one report to its parent")
	assert.Contains(t, answer, "child, call 2")
}

const budgetAgentYAML = `
name: agent
outputs:
  message: "{{ nodes.agent_loop._budget_message }}"
  stop_reason: "{{ nodes.agent_loop.stop_reason }}"
entry: [agent_loop]
nodes:
  - id: agent_loop
    type: loop
    while: outputs.tool_calls != null && size(outputs.tool_calls) > 0
    budget:
      max_cost_usd: 0.3
    inline:
      outputs:
        tool_calls: "{{nodes.call_llm.tool_calls}}"
        stop_reason: "{{nodes.call_llm.stop_reason}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
          save_message:
            role: "{{output.message.role}}"
            content: "{{output.message.text}}"
            tool_calls: "{{output.tool_calls}}"
          args:
            model: mock-model
            tools_config:
              preloaded_tools: [spawn_send]
              spawn: "{{[spawn(workflow.name, ['general'])]}}"
              permission: mutating
        - id: execute_tools
          type: execute_tools
          save_message:
            role: tool
            content: ""
            tool_results: "{{output.tool_results}}"
          args:
            tool_calls: "{{nodes.call_llm.tool_calls}}"
      edges:
        - from: call_llm
          cases:
            - to: execute_tools
              condition: nodes.call_llm.tool_calls != null && size(nodes.call_llm.tool_calls) > 0
`

// agentsModel plays three agents, told apart by the prompt each was given. Every
// call costs $0.10. The helper's first call returns once the parent and the child
// are each in their second, which last until its message is sent: it is the call
// that uses the budget up, and neither has read the message.
type agentsModel struct {
	sent  chan struct{}
	last  sync.WaitGroup
	mu    sync.Mutex
	calls map[string]int
}

// Name is the provider whose calls report what they cost.
func (m *agentsModel) Name() string { return "reliant" }

func (m *agentsModel) Model() models.Model {
	return models.Model{ID: "mock-model", Name: "Mock Model"}
}

func (m *agentsModel) ValidateKey(context.Context) error { return nil }

func (m *agentsModel) SendMessages(_ context.Context, _ []string, msgs []message.Message, _ []tools.Tool) (*llm.DriverResponse, error) {
	return m.next(msgs), nil
}

func (m *agentsModel) StreamResponse(_ context.Context, _ []string, msgs []message.Message, _ []tools.Tool) <-chan llm.DriverEvent {
	ch := make(chan llm.DriverEvent, 1)
	go func() {
		defer close(ch)
		ch <- llm.DriverEvent{Type: llm.EventComplete, Response: m.next(msgs)}
	}()
	return ch
}

func (m *agentsModel) next(msgs []message.Message) *llm.DriverResponse {
	agent := "parent"
	for i := range msgs {
		for _, text := range msgs[i].TextContents() {
			for _, name := range []string{"child", "helper"} {
				if strings.Contains(text.Text, "You are the "+name+".") {
					agent = name
				}
			}
		}
	}
	m.mu.Lock()
	m.calls[agent]++
	n := m.calls[agent]
	m.mu.Unlock()

	resp := &llm.DriverResponse{Content: fmt.Sprintf("%s, call %d", agent, n), FinishReason: message.FinishReasonEndTurn, Usage: llm.TokenUsage{TokenCount: 1, Cost: 0.1}}
	call := func(id, name, input string) {
		resp.ToolCalls = []message.ToolCall{{ID: id, Name: name, Input: input, Finished: true}}
		resp.FinishReason = message.FinishReasonToolUse
	}
	switch {
	case n > 1:
		if n == 2 && agent != "helper" {
			m.last.Done()
		}
		<-m.sent
		if agent == "child" {
			call(fmt.Sprintf("tc-helper-%d", n), "spawn", `{"preset":"general","prompt":"You are the helper."}`)
		}
	case agent == "parent":
		call("tc-child", "spawn", `{"preset":"general","prompt":"You are the child."}`)
	case agent == "child":
		call("tc-helper", "spawn", `{"preset":"general","prompt":"You are the helper."}`)
	default:
		m.last.Wait()
		call("tc-send", tools.SpawnSendToolName, `{"agent_id":"parent","subject":"Found it","message":"One more thing."}`)
	}
	return resp
}

// envNotifier rings the doorbell as rtemporal.AgentMessageNotifier does.
type envNotifier struct {
	env  *testsuite.TestWorkflowEnvironment
	sent chan struct{}
}

func (n envNotifier) NotifyAgentMessageQueued(_ context.Context, _, toThreadID string) {
	n.env.SignalWorkflow(v2.ThreadWakeSignalName, v2.ThreadWakeSignal{Thread: toThreadID, KeepsRunIdentity: true, FromOwnAgent: true})
	close(n.sent)
}

// workerTools is an executor of the tools the worker runs itself. It is not a
// *toolexec.RemoteExecutor, whose run first looks for a machine.
type workerTools struct{ toolexec.ToolExecutor }

type noAnnouncer struct{}

func (noAnnouncer) EmitChatRefetch(context.Context, string, db.RefetchType) error { return nil }

type usageRecords struct {
	mu   sync.Mutex
	recs []db.LLMCallUsage
}

func (u *usageRecords) RecordLLMCallUsage(_ context.Context, rec db.LLMCallUsage) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.recs = append(u.recs, rec)
	return true, nil
}
