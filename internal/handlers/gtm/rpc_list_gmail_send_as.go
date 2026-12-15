// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListGmailSendAs lists the addresses the caller's own Gmail connection can
// send as, for a channel's send-as alias picker.
func (s *Service) ListGmailSendAs(ctx context.Context, req *connect.Request[pb.ListGmailSendAsRequest]) (*connect.Response[pb.ListGmailSendAsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	list, err := s.deps.Service.ListGmailSendAs(ctx, a, gtmsvc.ListGmailSendAsInput{ChannelID: m.GetChannelId(), ConnectionID: m.GetConnectionId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListGmailSendAsResponse{Addresses: sendAsOut(list.Addresses), AliasesEnabled: list.AliasesEnabled}), nil
}
