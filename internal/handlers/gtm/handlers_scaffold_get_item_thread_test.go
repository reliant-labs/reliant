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

func TestGetItemThread_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetItemThreadRequest, pb.GetItemThreadResponse]{
		{
			Name: "a person's refresh is passed through, and the thread is mapped (Service.GetItemThread)",
			Req:  connect.NewRequest(&pb.GetItemThreadRequest{OrgId: testOrg, ItemId: "it1", Refresh: true}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetItemThreadFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.GetItemThreadInput) (gtmsvc.ItemThread, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.GetItemThreadInput{ItemID: "it1", Refresh: true}, in)
					return gtmsvc.ItemThread{
						State: gtmsvc.ThreadState{ItemID: "it1", GmailThreadID: "th1", NeedsResponse: true, LastInboundAt: &at, SentBy: "test-user"},
						Messages: []gtmsvc.ThreadMessage{{
							ID: "m1", ItemID: "it1", GmailMessageID: "g2", Direction: gtmsvc.EmailInbound, From: "Ann <a@example.com>",
							To: []string{"me@example.com"}, Subject: "Re: News", BodyText: "Yes", AutoReply: false, SentAt: at,
							IngestedVia: gtmsvc.IngestedViaFetch,
						}},
						CanRefresh: true, Refreshed: true,
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetItemThreadResponse]) {
				assert.True(t, resp.Msg.GetRefreshed())
				assert.True(t, resp.Msg.GetCanRefresh())
				assert.True(t, resp.Msg.GetState().GetNeedsResponse())
				assert.Equal(t, "th1", resp.Msg.GetState().GetGmailThreadId())
				assert.Equal(t, at, resp.Msg.GetState().GetLastInboundAt().AsTime())
				msgs := resp.Msg.GetMessages()
				if assert.Len(t, msgs, 1) {
					assert.Equal(t, pb.GtmEmailDirection_GTM_EMAIL_DIRECTION_INBOUND, msgs[0].GetDirection())
					assert.Equal(t, pb.GtmEmailIngestedVia_GTM_EMAIL_INGESTED_VIA_FETCH, msgs[0].GetIngestedVia())
					assert.Equal(t, "Yes", msgs[0].GetBodyText())
					assert.Equal(t, []string{"me@example.com"}, msgs[0].GetToAddrs())
				}
			},
		},
		{
			Name: "an API token is an Agent: the stored copy and the note",
			Req:  connect.NewRequest(&pb.GetItemThreadRequest{OrgId: testOrg, ItemId: "it1", Refresh: true}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.GetItemThreadFunc = func(_ context.Context, a gtmsvc.Actor, _ gtmsvc.GetItemThreadInput) (gtmsvc.ItemThread, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.ItemThread{RefreshNote: "stored copy"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetItemThreadResponse]) {
				assert.False(t, resp.Msg.GetRefreshed())
				assert.Equal(t, "stored copy", resp.Msg.GetRefreshNote())
			},
		},
		{
			Name: "a missing item is NotFound",
			Req:  connect.NewRequest(&pb.GetItemThreadRequest{OrgId: testOrg, ItemId: "nope"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetItemThreadFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetItemThreadInput) (gtmsvc.ItemThread, error) {
					return gtmsvc.ItemThread{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.GetItemThread)
}
