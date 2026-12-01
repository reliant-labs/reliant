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

func TestUpdateFirstPartySources_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateFirstPartySourcesRequest, pb.UpdateFirstPartySourcesResponse]{
		{
			Name: "a person replaces the lists",
			Req: connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{
				OrgId: testOrg, ExpectedRevision: 1, Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, ProductNames: []string{"Acme"},
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateFirstPartySourcesFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateFirstPartySourcesInput) (gtmsvc.FirstPartySources, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.UpdateFirstPartySourcesInput{ExpectedRevision: 1, Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, ProductNames: []string{"Acme"}}, in)
					return gtmsvc.FirstPartySources{OrgID: testOrg, Domains: in.Domains, Repos: in.Repos, ProductNames: in.ProductNames, Revision: 2, UpdatedBy: "test-user"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateFirstPartySourcesResponse]) {
				assert.Equal(t, int32(2), resp.Msg.GetSources().GetRevision())
				assert.Equal(t, []string{"acme.dev"}, resp.Msg.GetSources().GetDomains())
				assert.Equal(t, []string{"github.com/acme/"}, resp.Msg.GetSources().GetRepos())
				assert.Equal(t, []string{"Acme"}, resp.Msg.GetSources().GetProductNames())
			},
		},
		{
			Name: "an agent is PermissionDenied",
			Req:  connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: testOrg, Domains: []string{"acme.dev"}}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateFirstPartySourcesFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateFirstPartySourcesInput) (gtmsvc.FirstPartySources, error) {
					return gtmsvc.FirstPartySources{}, &gtmsvc.PersonOnlyError{Action: "set the org's first-party domains and repos"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "a bad entry is InvalidArgument",
			Req:  connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: testOrg, Domains: []string{"10.0.0.1"}}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateFirstPartySourcesFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateFirstPartySourcesInput) (gtmsvc.FirstPartySources, error) {
					return gtmsvc.FirstPartySources{}, &gtmsvc.ValidationError{Field: "domains", Reason: "an IP address is not a domain"}
				}
			},
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.UpdateFirstPartySources)
}
