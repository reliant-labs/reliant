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

func TestGetFirstPartySources_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetFirstPartySourcesRequest, pb.GetFirstPartySourcesResponse]{
		{
			Name: "none set is revision 0 with empty lists",
			Req:  connect.NewRequest(&pb.GetFirstPartySourcesRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetFirstPartySourcesFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.FirstPartySources, error) {
					return gtmsvc.FirstPartySources{OrgID: testOrg, Domains: []string{}, Repos: []string{}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetFirstPartySourcesResponse]) {
				assert.Equal(t, int32(0), resp.Msg.GetSources().GetRevision())
				assert.Empty(t, resp.Msg.GetSources().GetDomains())
				assert.Nil(t, resp.Msg.GetSources().GetUpdatedAt(), "no time for none set")
			},
		},
		{
			Name: "set lists come back",
			Req:  connect.NewRequest(&pb.GetFirstPartySourcesRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetFirstPartySourcesFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.FirstPartySources, error) {
					return gtmsvc.FirstPartySources{OrgID: testOrg, Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, Revision: 3}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetFirstPartySourcesResponse]) {
				assert.Equal(t, int32(3), resp.Msg.GetSources().GetRevision())
				assert.Equal(t, []string{"github.com/acme/"}, resp.Msg.GetSources().GetRepos())
			},
		},
	}, svc.GetFirstPartySources)
}
