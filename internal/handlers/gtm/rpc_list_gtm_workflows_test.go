package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListGtmWorkflows(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	fired := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListGtmWorkflowsRequest, pb.ListGtmWorkflowsResponse]{{
		Name: "a workflow maps with its campaigns, triggers and last run",
		Req:  connect.NewRequest(&pb.ListGtmWorkflowsRequest{OrgId: testOrg}),
		Ctx:  gtm.AuthedContext(t),
		Setup: func(t *testing.T) {
			m.ListWorkflowsFunc = func(_ context.Context, a gtmsvc.Actor) (gtmsvc.ListWorkflowsResult, error) {
				asPerson(t, a)
				return gtmsvc.ListWorkflowsResult{Truncated: true, Workflows: []gtmsvc.Workflow{{
					ID: "wf1", Name: "Weekly drafter", Slug: "weekly-drafter", OwnerID: "u1", Description: "Drafts.", Complete: true,
					Campaigns: []gtmsvc.WorkflowLink{{CampaignID: "c1", CampaignName: "Launch", Purpose: gtmsvc.WorkflowDrafter, Label: "Mondays"}},
					Triggers: []gtmsvc.WorkflowTrigger{
						{ID: "t1", Kind: gtmsvc.WorkflowTriggerSchedule, Enabled: true, Schedule: &gtmsvc.WorkflowSchedule{Cron: []string{"0 8 * * 1"}, Timezone: "owner", Own: true}},
						{Kind: gtmsvc.WorkflowTriggerIntegration, Integration: "gmail", Events: []string{"message.received"}},
					},
					Activity: gtmsvc.WorkflowActivity{Activations: 2, Enabled: true, LastFiredAt: &fired, LastRunState: gtmsvc.WorkflowRunSucceeded, LastRunChatID: "chat-1"},
				}}}, nil
			}
		},
		Check: func(t *testing.T, resp *connect.Response[pb.ListGtmWorkflowsResponse]) {
			assert.True(t, resp.Msg.GetTruncated())
			require.Len(t, resp.Msg.GetWorkflows(), 1)
			w := resp.Msg.GetWorkflows()[0]
			assert.Equal(t, "weekly-drafter", w.GetWorkflowSlug())
			assert.Equal(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER, w.GetCampaigns()[0].GetPurpose())
			assert.Equal(t, "Launch", w.GetCampaigns()[0].GetCampaignName())
			s := w.GetTriggers()[0]
			assert.Equal(t, pb.GtmWorkflowTriggerKind_GTM_WORKFLOW_TRIGGER_KIND_SCHEDULE, s.GetKind())
			assert.Equal(t, "t1", s.GetTriggerId())
			assert.Equal(t, []string{"0 8 * * 1"}, s.GetSchedule().GetCron())
			assert.True(t, s.GetSchedule().GetOwn())
			assert.Nil(t, w.GetTriggers()[1].GetSchedule())
			assert.Equal(t, "gmail", w.GetTriggers()[1].GetIntegration())
			assert.Equal(t, int32(2), w.GetActivationCount())
			assert.Equal(t, fired, w.GetLastFiredAt().AsTime())
			assert.Equal(t, "chat-1", w.GetLastRunChatId())
		},
	}}, svc.ListGtmWorkflows)
}
