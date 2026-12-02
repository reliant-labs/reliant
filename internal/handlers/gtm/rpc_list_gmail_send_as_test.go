// Copyright (c) 2026 Reliant Labs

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

func TestListGmailSendAs(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListGmailSendAsRequest, pb.ListGmailSendAsResponse]{
		{
			Name: "a person lists a channel's send-as addresses (Service.ListGmailSendAs)",
			Req:  connect.NewRequest(&pb.ListGmailSendAsRequest{OrgId: testOrg, ChannelId: "ch-1", ConnectionId: "conn-1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListGmailSendAsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListGmailSendAsInput) (gtmsvc.SendAsList, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ListGmailSendAsInput{ChannelID: "ch-1", ConnectionID: "conn-1"}, in)
					return gtmsvc.SendAsList{AliasesEnabled: true, Addresses: []gtmsvc.SendAsAddress{
						{Email: "me@example.com", IsPrimary: true, IsDefault: true, VerificationStatus: "accepted", Sendable: true},
						{Email: "press@example.com", DisplayName: "Press", VerificationStatus: "pending"},
					}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListGmailSendAsResponse]) {
				assert.True(t, resp.Msg.GetAliasesEnabled())
				got := resp.Msg.GetAddresses()
				if assert.Len(t, got, 2) {
					assert.True(t, got[0].GetSendable())
					assert.True(t, got[0].GetIsPrimary())
					assert.Equal(t, "press@example.com", got[1].GetEmail())
					assert.Equal(t, "Press", got[1].GetDisplayName())
					assert.Equal(t, "pending", got[1].GetVerificationStatus())
					assert.False(t, got[1].GetSendable())
				}
			},
		},
		{
			Name: "aliases off on this server: aliases_enabled false, nothing listed",
			Req:  connect.NewRequest(&pb.ListGmailSendAsRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListGmailSendAsFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ListGmailSendAsInput) (gtmsvc.SendAsList, error) {
					return gtmsvc.SendAsList{}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListGmailSendAsResponse]) {
				assert.False(t, resp.Msg.GetAliasesEnabled())
				assert.Empty(t, resp.Msg.GetAddresses())
			},
		},
		{
			Name: "a server that cannot read Gmail settings is Unavailable",
			Req:  connect.NewRequest(&pb.ListGmailSendAsRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListGmailSendAsFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ListGmailSendAsInput) (gtmsvc.SendAsList, error) {
					return gtmsvc.SendAsList{}, gtmsvc.ErrSendAsUnavailable
				}
			},
			WantErr: connect.CodeUnavailable,
		},
		{
			Name: "an API token is an Agent: PermissionDenied",
			Req:  connect.NewRequest(&pb.ListGmailSendAsRequest{OrgId: testOrg}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.ListGmailSendAsFunc = func(_ context.Context, a gtmsvc.Actor, _ gtmsvc.ListGmailSendAsInput) (gtmsvc.SendAsList, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.SendAsList{}, &gtmsvc.PersonOnlyError{Action: "list Gmail send-as addresses"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.ListGmailSendAs)
}
