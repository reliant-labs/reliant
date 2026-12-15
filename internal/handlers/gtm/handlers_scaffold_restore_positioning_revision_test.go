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

func TestRestorePositioningRevision_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.RestorePositioningRevisionRequest, pb.RestorePositioningRevisionResponse]{
		{
			Name: "a person restores as a new revision",
			Req:  connect.NewRequest(&pb.RestorePositioningRevisionRequest{OrgId: testOrg, Revision: 1, ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RestorePositioningRevisionFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.RestorePositioningRevisionInput) (gtmsvc.Positioning, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 2}, in)
					return gtmsvc.Positioning{OrgID: testOrg, Revision: 3, PositioningMD: "v1", UpdatedByKind: gtmsvc.WrittenByPerson}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.RestorePositioningRevisionResponse]) {
				assert.Equal(t, int32(3), resp.Msg.GetPositioning().GetRevision())
				assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_PERSON, resp.Msg.GetPositioning().GetUpdatedByKind())
			},
		},
		{
			Name: "a stale expected revision is Aborted",
			Req:  connect.NewRequest(&pb.RestorePositioningRevisionRequest{OrgId: testOrg, Revision: 1, ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RestorePositioningRevisionFunc = func(context.Context, gtmsvc.Actor, gtmsvc.RestorePositioningRevisionInput) (gtmsvc.Positioning, error) {
					return gtmsvc.Positioning{}, &gtmsvc.RevisionConflictError{ID: testOrg, Expected: 2, Current: 4}
				}
			},
			WantErr: connect.CodeAborted,
		},
		{
			Name: "an agent is PermissionDenied",
			Req:  connect.NewRequest(&pb.RestorePositioningRevisionRequest{OrgId: testOrg, Revision: 1, ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RestorePositioningRevisionFunc = func(context.Context, gtmsvc.Actor, gtmsvc.RestorePositioningRevisionInput) (gtmsvc.Positioning, error) {
					return gtmsvc.Positioning{}, &gtmsvc.PersonOnlyError{Action: "restore an earlier positioning"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.RestorePositioningRevision)
}
