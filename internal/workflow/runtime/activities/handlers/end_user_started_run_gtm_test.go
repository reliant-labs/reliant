// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// serverTools is the worker's executor as far as server tools go: they run in
// this process, and there is no machine to route to.
func serverTools(factory *tools.ToolsFactory) toolexec.ToolExecutor {
	executor := toolexec.NewRemoteExecutor(nil)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(factory))
	return executor
}

// Every GTM tool in the registry is refused, so a new one is too.
func TestEndUserStartedRunIsRefusedEveryGtmTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	marked := &ExecuteToolsActivity{triggers: markedLaunch{}}
	unreadable := &ExecuteToolsActivity{triggers: unreadableLaunch{}}
	ordinary := &ExecuteToolsActivity{triggers: &attendanceStore{}, limits: &launchLimits{chats: &launchChats{}}}
	found := 0
	for _, def := range tools.GetToolRegistry() {
		if !slices.Contains(def.Tags, tools.TagGTM) {
			continue
		}
		found++
		assert.Contains(t, marked.endUserStartedRefusal(ctx, "chat", def.Name), "end users", def.Name)
		assert.Contains(t, unreadable.endUserStartedRefusal(ctx, "chat", def.Name), "could not be read", def.Name)
		assert.Empty(t, ordinary.endUserStartedRefusal(ctx, "chat", def.Name), def.Name)
	}
	assert.NotZero(t, found)
}

var gtmEntitled = &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
	return true, nil
}}

type oneGmailAccount struct{}

func (oneGmailAccount) GmailAccount(context.Context, gtm.Actor, string) (email.Account, error) {
	return email.Account{ConnectionID: "conn-1", Address: "owner@example.com"}, nil
}

// gtmOrgFor gives the fixture's chat an org and returns its id.
func gtmOrgFor(t *testing.T, f *noMachineFixture) string {
	t.Helper()
	const orgID = "55949942-3ee9-4cfc-bb7c-817bdba75186"
	_, err := f.h.DB().Exec(`UPDATE chats SET org_id = $1 WHERE id = $2`, orgID, f.chat.ID)
	require.NoError(t, err)
	return orgID
}

// An email an auto-send rule covers needs no card, and still is not sent from
// a run started from an end user's run.
func TestEndUserStartedRunSendsNoGtmEmail(t *testing.T) {
	testkit.Slow(t, "runs the send through pgtest's Postgres")
	t.Parallel()
	for name, marked := range map[string]bool{"started from an end user's run": true, "ordinary run": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := setupNoMachineFixture(t, false)
			orgID := gtmOrgFor(t, f)
			if marked {
				markLaunchedFromEndUserRun(t, f)
			}
			var sent atomic.Int32
			service := gtm.New(gtm.Deps{
				Store: gtm.NewStore(f.h.Repo().ORM()), Gate: gtmEntitled,
				Email: &gtm.MockEmail{SendFunc: func(context.Context, gtm.Actor, gtm.EmailRun, gtm.EmailMessage) (gtm.SendResult, error) {
					sent.Add(1)
					return gtm.SendResult{MessageID: "message-1"}, nil
				}},
			})
			owner := gtm.Actor{UserID: f.chat.UserID, OrgID: orgID, Kind: gtm.ActorPerson}
			_, err := service.CreateAutoRule(ctx, owner, gtm.CreateAutoRuleInput{Kind: gtm.AutoRuleEmailSend, Settings: gtm.AutoRuleSettings{
				Name: "Outreach", Enabled: true, AllCampaigns: true, Formats: []gtm.ItemFormat{gtm.FormatEmail},
				AllowedDomains: []string{"example.com"}, ConnectionID: "conn-1", SenderAddress: "owner@example.com",
			}})
			require.NoError(t, err)
			item, err := service.CreateItem(ctx, owner, gtm.CreateItemInput{
				Format: gtm.FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"ann@example.com"}, EmailSubject: "News",
			})
			require.NoError(t, err)
			approved := gtm.ItemApproved
			item, err = service.UpdateItem(ctx, owner, gtm.UpdateItemInput{ID: item.ID, ExpectedRevision: item.Revision, Status: &approved})
			require.NoError(t, err)

			factory := tools.NewToolsFactory(&tools.ToolsOptions{
				Repo: f.h.Repo().ORM(), GTM: service, GTMEmail: email.NewApprover(service, oneGmailAccount{}),
			})
			caps := tools.ResolveCapabilities(tools.CapabilityInputs{
				Access:           tools.ResolveToolAccess([]string{tools.ToolSendGtmEmail}, nil, nil),
				Permission:       tools.PermissionOrchestrator,
				EntitledFeatures: map[string]bool{string(featuregate.GTM): true},
			}).Proto()
			call := message.ToolCall{ID: "call-send", Name: tools.ToolSendGtmEmail,
				Input: `{"item_id":"` + item.ID + `","expected_revision":` + strconv.Itoa(int(item.Revision)) + `}`}

			preview, err := NewAutomationApprovalActivity(factory).
				WithExecutionStore(catalogpintest.Repo(t, f.h.Repo()), NewTriggerReads(f.h.Repo().ORM()), workspaceRowsOf(f.h.Repo())).
				Execute(ctx, types.AutomationApprovalInput{ChatID: f.chat.ID, Thread: f.chat.ID, ToolCallID: call.ID, ToolName: call.Name, ToolInput: call.Input, Capabilities: caps})
			require.NoError(t, err)
			out := f.execute(t, serverTools(factory), caps, call)
			require.Len(t, out.GetToolResults(), 1)
			result := out.GetToolResults()[0]

			if marked {
				assert.Contains(t, preview.Refusal, "end users")
				assert.True(t, result.GetIsError(), result.GetContent())
				assert.Contains(t, result.GetContent(), "end users")
				assert.Zero(t, sent.Load())
				return
			}
			assert.Empty(t, preview.Refusal)
			assert.True(t, preview.NoApproval, "the rule covers it, so there is no card")
			assert.False(t, result.GetIsError(), result.GetContent())
			assert.Equal(t, int32(1), sent.Load())
		})
	}
}

// A workflow step is refused a GTM tool as an agent's call is.
func TestEndUserStartedRunStepDoesNotReachAGtmTool(t *testing.T) {
	t.Parallel()
	for name, marked := range map[string]bool{"started from an end user's run": true, "ordinary run": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupNoMachineFixture(t, false)
			gtmOrgFor(t, f)
			if marked {
				markLaunchedFromEndUserRun(t, f)
			}
			executor := newMockToolExecutor()
			step := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
				Store: catalogpintest.Repo(t, f.h.Repo()), Triggers: NewTriggerReads(f.h.Repo().ORM()),
				Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()),
				ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM()),
			}).WithFeatureGate(gtmEntitled)
			var out reliantv1.InvokeToolOutput
			err := f.h.ExecuteActivity(step.Execute, ActivityInput{
				Runtime: RuntimeContext{ChatID: f.chat.ID, Thread: f.chat.ID, WorkflowID: "run", StepID: "record"},
				Node: &reliantv1.Node{Id: "record", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
					Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.ToolRecordGtmReply}},
				}}},
			}, &out)
			reached := executor.GetExecutionCount(invokeToolCallID("run", "record", "", 0))
			if marked {
				// The step fails, as an end user's run's does.
				require.ErrorContains(t, err, "end users")
				assert.Zero(t, reached)
				return
			}
			require.NoError(t, err)
			assert.False(t, out.IsError, out.Content)
			assert.Equal(t, 1, reached)
		})
	}
}
