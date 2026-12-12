// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// The linked-workflow rpcs over the real domain and Postgres: templates seed
// and map both ways, only a person upserts one (an access token is an
// Agent), and with no workflow catalog wired a link is Unavailable.
func TestGtmWorkflowRPCs(t *testing.T) {
	svc, _ := matrixService(t)
	alice := sessionCtx(t, "alice")
	token := tokenCtx("alice", orgA)

	list, err := svc.ListWorkflowTemplates(token, connect.NewRequest(&pb.ListWorkflowTemplatesRequest{OrgId: orgA}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetTemplates(), len(gtmsvc.DefaultWorkflowTemplates()))
	mcp := map[string]bool{}
	for _, tpl := range list.Msg.GetTemplates() {
		mcp[tpl.GetKey()] = tpl.GetNeedsMcp()
		assert.Equal(t, pb.GtmWorkflowTemplateSource_GTM_WORKFLOW_TEMPLATE_SOURCE_SEED, tpl.GetSource())
		assert.NotEqual(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_UNSPECIFIED, tpl.GetPurpose(), tpl.GetKey())
	}
	assert.False(t, mcp["prospect-finder"], "v2 searches Apollo through its REST integration, no MCP")
	assert.False(t, mcp["crm-sync"], "an HTTP workflow, no MCP")
	assert.False(t, mcp["drafter"])

	got, err := svc.GetWorkflowTemplate(token, connect.NewRequest(&pb.GetWorkflowTemplateRequest{OrgId: orgA, Key: "crm-sync"}))
	require.NoError(t, err)
	tpl := got.Msg.GetTemplate()
	assert.Equal(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_CRM_SYNC, tpl.GetPurpose())
	assert.Contains(t, tpl.GetDefinition(), "campaign_id")

	setPool := &pb.UpsertWorkflowTemplateRequest{OrgId: orgA, Id: tpl.GetId(), ExpectedRevision: tpl.GetRevision(), DefaultMachinePoolId: proto.String("pool-1")}
	_, err = svc.UpsertWorkflowTemplate(token, connect.NewRequest(setPool))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "an access token may not edit a template")
	up, err := svc.UpsertWorkflowTemplate(alice, connect.NewRequest(setPool))
	require.NoError(t, err)
	assert.Equal(t, "pool-1", up.Msg.GetTemplate().GetDefaultMachinePoolId())
	assert.False(t, up.Msg.GetTemplate().GetNeedsMcp())

	created, err := svc.UpsertWorkflowTemplate(alice, connect.NewRequest(&pb.UpsertWorkflowTemplateRequest{
		OrgId: orgA, Key: "launch", Name: proto.String("Launch"), Purpose: pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_OTHER.Enum(),
		Definition: proto.String(tpl.GetDefinition()), NeedsMcp: proto.Bool(true),
	}))
	require.NoError(t, err)
	assert.True(t, created.Msg.GetCreated())
	assert.Equal(t, pb.GtmWorkflowTemplateSource_GTM_WORKFLOW_TEMPLATE_SOURCE_PERSON, created.Msg.GetTemplate().GetSource())

	_, err = svc.UpsertWorkflowTemplate(alice, connect.NewRequest(&pb.UpsertWorkflowTemplateRequest{OrgId: orgA, Key: "nope"}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a create without its fields")

	strategy, err := svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgA, Name: "Grow"}))
	require.NoError(t, err)
	camp, err := svc.CreateCampaign(alice, connect.NewRequest(&pb.CreateCampaignRequest{OrgId: orgA, Name: "Outreach", StrategyId: strategy.Msg.GetStrategy().GetId()}))
	require.NoError(t, err)
	campID := camp.Msg.GetCampaign().GetId()

	_, err = svc.LinkCampaignWorkflow(alice, connect.NewRequest(&pb.LinkCampaignWorkflowRequest{
		OrgId: orgA, CampaignId: campID, WorkflowId: "wf-1", Purpose: pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER,
	}))
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "no workflow catalog is wired here")
	_, err = svc.LinkCampaignWorkflow(alice, connect.NewRequest(&pb.LinkCampaignWorkflowRequest{OrgId: orgA, CampaignId: campID, WorkflowId: "wf-1"}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a purpose is required")

	links, err := svc.ListCampaignWorkflows(alice, connect.NewRequest(&pb.ListCampaignWorkflowsRequest{OrgId: orgA, CampaignId: campID}))
	require.NoError(t, err)
	assert.Empty(t, links.Msg.GetWorkflows())
	_, err = svc.UnlinkCampaignWorkflow(alice, connect.NewRequest(&pb.UnlinkCampaignWorkflowRequest{OrgId: orgA, CampaignId: campID, WorkflowId: "wf-1"}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}
