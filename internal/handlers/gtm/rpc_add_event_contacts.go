// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// AddEventContacts links contacts to an event, each with its note; one
// already linked has its role and note replaced.
func (s *Service) AddEventContacts(ctx context.Context, req *connect.Request[pb.AddEventContactsRequest]) (*connect.Response[pb.AddEventContactsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.AddEventContactsInput{EventID: m.GetEventId()}
	for _, c := range m.GetContacts() {
		note := c.GetNoteMd()
		in.Contacts = append(in.Contacts, gtmsvc.EventContactInput{
			ContactID: c.GetContactId(), Role: enumIn[gtmsvc.EventContactRole](c.GetRole()), NoteMD: &note,
		})
	}
	out, err := s.deps.Service.AddEventContacts(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.AddEventContactsResponse{Contacts: eventContactsOut(out)}), nil
}
