// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestUpsertCampaignTemplate_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	valid := func() *pb.UpsertCampaignTemplateRequest {
		return &pb.UpsertCampaignTemplateRequest{
			OrgId: testOrg, Key: "launch", Name: "Launch",
			Steps:          []*pb.GtmCampaignTemplateStep{{Title: "Announce", DescriptionMd: "d", Kind: pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_PUBLISH}},
			DefaultFormats: []string{"GTM_ITEM_FORMAT_SHORT_POST"},
		}
	}

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpsertCampaignTemplateRequest, pb.UpsertCampaignTemplateResponse]{
		{
			Name: "the whole template passes to the domain as the person",
			Req:  connect.NewRequest(valid()),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpsertCampaignTemplateFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpsertCampaignTemplateInput) (gtmsvc.UpsertCampaignTemplateResult, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.UpsertCampaignTemplateInput{
						Key: "launch", Name: "Launch",
						Steps:          []gtmsvc.TemplateStep{{Title: "Announce", DescriptionMD: "d", Kind: gtmsvc.StepKindPublish}},
						DefaultFormats: []gtmsvc.ItemFormat{gtmsvc.FormatShortPost},
					}, in)
					return gtmsvc.UpsertCampaignTemplateResult{Template: gtmsvc.CampaignTemplate{ID: "t1", Key: in.Key, Revision: 1}, Created: true}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpsertCampaignTemplateResponse]) {
				assert.True(t, resp.Msg.GetCreated())
				assert.Equal(t, "launch", resp.Msg.GetTemplate().GetKey())
			},
		},
		{
			Name: "the domain's person-only refusal is PermissionDenied",
			Req:  connect.NewRequest(valid()),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpsertCampaignTemplateFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpsertCampaignTemplateInput) (gtmsvc.UpsertCampaignTemplateResult, error) {
					return gtmsvc.UpsertCampaignTemplateResult{}, &gtmsvc.PersonOnlyError{Action: "change a campaign template"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "a key that is not a slug is InvalidArgument",
			Req:  connect.NewRequest(&pb.UpsertCampaignTemplateRequest{OrgId: testOrg, Key: "Not A Slug", Name: "x", Steps: valid().GetSteps()}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
			},
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.UpsertCampaignTemplate)
}
