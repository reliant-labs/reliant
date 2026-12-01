// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListCampaignTemplates_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListCampaignTemplatesRequest, pb.ListCampaignTemplatesResponse]{
		{
			Name: "templates map out with their steps and format names",
			Req:  connect.NewRequest(&pb.ListCampaignTemplatesRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListCampaignTemplatesFunc = func(_ context.Context, a gtmsvc.Actor) (gtmsvc.ListCampaignTemplatesResult, error) {
					asPerson(t, a)
					return gtmsvc.ListCampaignTemplatesResult{Templates: []gtmsvc.CampaignTemplate{{
						ID: "t1", Key: gtmsvc.TemplateOutreach, Name: "Outreach", Source: gtmsvc.CampaignTemplateSourceSeed, Revision: 1,
						Steps:          []gtmsvc.TemplateStep{{Title: "Send", Kind: gtmsvc.StepKindSend}},
						DefaultFormats: []gtmsvc.ItemFormat{gtmsvc.FormatColdOutreach},
					}}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListCampaignTemplatesResponse]) {
				require.Len(t, resp.Msg.GetTemplates(), 1)
				tpl := resp.Msg.GetTemplates()[0]
				assert.Equal(t, "outreach", tpl.GetKey())
				assert.Equal(t, pb.GtmCampaignTemplateSource_GTM_CAMPAIGN_TEMPLATE_SOURCE_SEED, tpl.GetSource())
				assert.Equal(t, pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_SEND, tpl.GetSteps()[0].GetKind())
				assert.Equal(t, []string{"GTM_ITEM_FORMAT_COLD_OUTREACH"}, tpl.GetDefaultFormats())
			},
		},
		{
			Name: "a refusal is NotFound",
			Req:  connect.NewRequest(&pb.ListCampaignTemplatesRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListCampaignTemplatesFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.ListCampaignTemplatesResult, error) {
					return gtmsvc.ListCampaignTemplatesResult{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.ListCampaignTemplates)
}
