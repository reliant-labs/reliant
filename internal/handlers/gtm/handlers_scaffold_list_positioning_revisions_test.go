// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListPositioningRevisions_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListPositioningRevisionsRequest, pb.ListPositioningRevisionsResponse]{
		{
			Name: "each revision whole, with who wrote it",
			Req:  connect.NewRequest(&pb.ListPositioningRevisionsRequest{OrgId: testOrg, PageSize: 5, PageToken: "t"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListPositioningRevisionsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListPositioningRevisionsInput) (gtmsvc.ListPositioningRevisionsResult, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ListPositioningRevisionsInput{PageSize: 5, PageToken: "t"}, in)
					return gtmsvc.ListPositioningRevisionsResult{Revisions: []gtmsvc.PositioningRevision{
						{Revision: 3, PositioningMD: "v1 again", ActorKind: gtmsvc.WrittenByPerson, ActorUserID: "u1", RestoredFromRevision: 1, CreatedAt: at},
						{Revision: 2, PositioningMD: "agent draft", BusinessType: gtmsvc.BusinessDeveloperTools, ActorKind: gtmsvc.WrittenByAgent, ActorUserID: "u1", CreatedAt: at},
					}, NextPageToken: "n"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListPositioningRevisionsResponse]) {
				revs := resp.Msg.GetRevisions()
				assert.Len(t, revs, 2)
				assert.Equal(t, int32(1), revs[0].GetRestoredFromRevision())
				assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_PERSON, revs[0].GetActorKind())
				assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, revs[1].GetActorKind())
				assert.Equal(t, pb.GtmBusinessType_GTM_BUSINESS_TYPE_DEVELOPER_TOOLS, revs[1].GetBusinessType())
				assert.Equal(t, testOrg, revs[1].GetOrgId())
				assert.Equal(t, "n", resp.Msg.GetNextPageToken())
			},
		},
		{
			Name: "a refused caller is NotFound",
			Req:  connect.NewRequest(&pb.ListPositioningRevisionsRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListPositioningRevisionsFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ListPositioningRevisionsInput) (gtmsvc.ListPositioningRevisionsResult, error) {
					return gtmsvc.ListPositioningRevisionsResult{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.ListPositioningRevisions)
}
