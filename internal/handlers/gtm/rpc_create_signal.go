// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// CreateSignal stores a thread a person pasted as a NEW MANUAL signal, or
// returns the one the org already has for that URL.
func (s *Service) CreateSignal(ctx context.Context, req *connect.Request[pb.CreateSignalRequest]) (*connect.Response[pb.CreateSignalResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.CreateSignalInput{
		URL: m.GetUrl(), Title: m.GetTitle(), WhereLabel: m.GetWhereLabel(), Author: m.GetAuthor(),
		Excerpt: m.GetExcerpt(), Kind: m.GetKind(),
	}
	if in.PostedAt, err = timeIn("posted_at", m.GetPostedAt()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	res, err := s.deps.Service.CreateSignal(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateSignalResponse{Signal: signalOut(res.Signal), Created: res.Created}), nil
}
