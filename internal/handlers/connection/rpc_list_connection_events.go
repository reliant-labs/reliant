package connection

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectionrpc"
	"github.com/reliant-labs/reliant/internal/db/core"
)

const (
	defaultEventsPage = 100
	maxEventsPage     = 500 // the store takes up to maxEventsPage+1: the row that says another page exists
	maxEventKinds     = 20
	maxEventKindLen   = 64
	pageTokenPrefix   = "e1:"
)

// ListConnectionEvents pages a connection's audit trail, newest first.
//
// Who sees which rows is connections.Service.QueryEvents's rule: the owner of
// a personal connection and an org's owners and admins (as a person) see
// every row; any other member sees only their own. The page token is a
// keyset cursor and carries nothing but a position, so it widens no one's
// view: the filters and the visibility are applied to every page afresh.
func (s *Service) ListConnectionEvents(ctx context.Context, req *connect.Request[reliantv1.ListConnectionEventsRequest]) (*connect.Response[reliantv1.ListConnectionEventsResponse], error) {
	userID, err := connectionrpc.Caller(ctx)
	if err != nil {
		return nil, err
	}
	f, err := eventFilter(req.Msg)
	if err != nil {
		return nil, err
	}
	evs, err := s.deps.Connections.QueryEvents(ctx, userID, req.Msg.GetOwnerOrgId(), f)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	// QueryEvents was asked for one row more than the page: that row only
	// says whether an older page exists.
	next := ""
	if len(evs) > f.Limit-1 {
		evs = evs[:f.Limit-1]
		next = encodePageToken(evs[len(evs)-1].ID)
	}
	out := make([]*reliantv1.ConnectionEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, connectionEventToProto(e))
	}
	return connect.NewResponse(&reliantv1.ListConnectionEventsResponse{Events: out, NextPageToken: next}), nil
}

// eventFilter is the request as the store's filter, with Limit one more than
// the page the caller asked for (see ListConnectionEvents).
func eventFilter(m *reliantv1.ListConnectionEventsRequest) (core.ConnectionEventFilter, error) {
	limit := int(m.GetLimit())
	if limit <= 0 {
		limit = defaultEventsPage
	}
	if limit > maxEventsPage {
		limit = maxEventsPage
	}
	f := core.ConnectionEventFilter{
		ConnectionID: m.GetId(), RunID: m.GetRunId(), Limit: limit + 1, BeforeID: m.GetBeforeId(),
	}
	if len(m.GetKinds()) > maxEventKinds {
		return f, svcerr.Wrap(svcerr.InvalidArgument("too many kinds"))
	}
	for _, k := range m.GetKinds() {
		if k == "" || len(k) > maxEventKindLen {
			return f, svcerr.Wrap(svcerr.InvalidArgument("a kind is empty or too long"))
		}
	}
	f.Kinds = m.GetKinds()
	if m.Since != nil {
		if err := m.Since.CheckValid(); err != nil {
			return f, svcerr.Wrap(svcerr.InvalidArgument("since is not a valid time"))
		}
		t := m.Since.AsTime()
		f.Since = &t
	}
	if tok := m.GetPageToken(); tok != "" {
		id, err := decodePageToken(tok)
		if err != nil {
			return f, svcerr.Wrap(svcerr.InvalidArgument("page_token is not valid"))
		}
		f.BeforeID = id
	}
	return f, nil
}

func encodePageToken(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(pageTokenPrefix + strconv.FormatInt(id, 10)))
}

func decodePageToken(tok string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || !strings.HasPrefix(string(raw), pageTokenPrefix) {
		return 0, errBadPageToken
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(string(raw), pageTokenPrefix), 10, 64)
	if err != nil || id <= 0 {
		return 0, errBadPageToken
	}
	return id, nil
}

var errBadPageToken = svcerr.InvalidArgument("page_token is not valid")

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
