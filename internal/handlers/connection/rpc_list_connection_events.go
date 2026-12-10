package connection

import (
	"context"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectionrpc"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func (s *Service) ListConnectionEvents(ctx context.Context, req *connect.Request[reliantv1.ListConnectionEventsRequest]) (*connect.Response[reliantv1.ListConnectionEventsResponse], error) {
	// The filters and paging of the audit list are declared ahead of their
	// behaviour: a request that sets one is refused rather than answered
	// unfiltered, which a caller would read as "nothing matched".
	if m := req.Msg; len(m.GetKinds()) > 0 || m.Since != nil || m.RunId != nil || m.PageToken != nil {
		return nil, svcerr.Wrap(svcerr.InvalidArgument("filtering and paging connection events by kinds, since, run_id or page_token is not supported yet"))
	}
	org := req.Msg.GetOwnerOrgId()
	caller := connectionrpc.Caller
	if org != "" {
		caller = orgAdminCaller
	}
	userID, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	var evs []core.ConnectionEvent
	if org != "" {
		evs, err = s.deps.Connections.EventsOrg(ctx, userID, org, req.Msg.GetId(), int(req.Msg.GetLimit()), req.Msg.GetBeforeId())
	} else {
		evs, err = s.deps.Connections.Events(ctx, userID, req.Msg.GetId(), int(req.Msg.GetLimit()), req.Msg.GetBeforeId())
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	out := make([]*reliantv1.ConnectionEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, connectionEventToProto(e))
	}
	return connect.NewResponse(&reliantv1.ListConnectionEventsResponse{Events: out}), nil
}

func connectionEventToProto(e core.ConnectionEvent) *reliantv1.ConnectionEvent {
	ev := &reliantv1.ConnectionEvent{
		Id: e.ID, ConnectionId: e.ConnectionID, Kind: e.Kind, RunId: e.RunID, NodeId: e.NodeID,
		ToolCallId: e.ToolCallID, Actor: e.Actor, At: e.At.UTC().Format(time.RFC3339), UserId: e.UserID,
		Host: e.Host, Method: e.Method, HttpStatus: int32(e.HTTPStatus), Outcome: e.Outcome,
		GrantId: e.GrantID, Reason: e.Reason,
	}
	if p := e.Principal; p != nil && p.Kind == core.GrantPrincipalWorkflow {
		ev.Principal = &reliantv1.WorkflowPrincipal{
			Source: workflowSourceToProto(p.Source), WorkflowId: p.WorkflowID,
			ProjectId: p.ProjectID, Path: p.Path, DefinitionDigest: p.Digest,
		}
	}
	return ev
}

func workflowSourceToProto(s string) reliantv1.WorkflowSource {
	switch s {
	case core.WorkflowSourceAccount:
		return reliantv1.WorkflowSource_WORKFLOW_SOURCE_ACCOUNT
	case core.WorkflowSourceProject:
		return reliantv1.WorkflowSource_WORKFLOW_SOURCE_PROJECT
	}
	return reliantv1.WorkflowSource_WORKFLOW_SOURCE_UNSPECIFIED
}
