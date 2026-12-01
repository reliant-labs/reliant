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

func TestGetStyleGuides_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetStyleGuidesRequest, pb.GetStyleGuidesResponse]{
		{
			Name: "the domain's order (ORG, CHANNEL, FORMAT, ANGLE) is kept",
			Req:  connect.NewRequest(&pb.GetStyleGuidesRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetStyleGuidesFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.GetStyleGuidesInput) ([]gtmsvc.StyleGuide, error) {
					asPerson(t, a)
					assert.Empty(t, in.Scope, "unset is every scope")
					return []gtmsvc.StyleGuide{
						{ID: "g1", Scope: gtmsvc.ScopeOrg}, {ID: "g2", Scope: gtmsvc.ScopeChannel, ScopeRef: "ch1"},
						{ID: "g3", Scope: gtmsvc.ScopeFormat, ScopeRef: "GTM_ITEM_FORMAT_LONG_POST"}, {ID: "g4", Scope: gtmsvc.ScopeAngle, ScopeRef: "a1"},
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetStyleGuidesResponse]) {
				var scopes []pb.GtmStyleScope
				for _, g := range resp.Msg.GetGuides() {
					scopes = append(scopes, g.GetScope())
				}
				require.Equal(t, []pb.GtmStyleScope{
					pb.GtmStyleScope_GTM_STYLE_SCOPE_ORG, pb.GtmStyleScope_GTM_STYLE_SCOPE_CHANNEL,
					pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT, pb.GtmStyleScope_GTM_STYLE_SCOPE_ANGLE,
				}, scopes)
			},
		},
		{
			Name: "a scope filter passes through",
			Req:  connect.NewRequest(&pb.GetStyleGuidesRequest{OrgId: testOrg, Scope: pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT.Enum()}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetStyleGuidesFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.GetStyleGuidesInput) ([]gtmsvc.StyleGuide, error) {
					assert.Equal(t, gtmsvc.ScopeFormat, in.Scope)
					return nil, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetStyleGuidesResponse]) {
				assert.Empty(t, resp.Msg.GetGuides())
			},
		},
	}, svc.GetStyleGuides)
}
