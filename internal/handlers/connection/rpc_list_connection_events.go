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
	"github.com/reliant-labs/reliant/internal/authz"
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
	chats, err := s.eventChats(ctx, userID, evs)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	out := make([]*reliantv1.ConnectionEvent, 0, len(evs))
	for _, e := range evs {
		ev := connectionEventToProto(e)
		if chat, recorded := chats[e.ChatID]; recorded {
			ev.ChatId, ev.ChatTitle, ev.ChatHidden = chat.id, chat.title, chat.hidden
		}
		out = append(out, ev)
	}
	return connect.NewResponse(&reliantv1.ListConnectionEventsResponse{Events: out, NextPageToken: next}), nil
}

// eventChat is what one caller is told about a chat: which one it is, or only
// that there is one.
type eventChat struct {
	id, title string
	hidden    bool
}

// eventChats answers for each chat evs name, by id, whether userID may open it
// now: the chat's own read decision (authz.ReadChatAccess, viewer reads on),
// made afresh for every page. Seeing the connection's history opens no chat. A
// decision that cannot be made hides the chat, and one that is gone is left
// out.
func (s *Service) eventChats(ctx context.Context, userID string, evs []core.ConnectionEvent) (map[string]eventChat, error) {
	named := map[string]bool{}
	var ids []string
	for _, e := range evs {
		if e.ChatID != "" && !named[e.ChatID] {
			named[e.ChatID] = true
			ids = append(ids, e.ChatID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.deps.Chats.ListChatRowsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	reads := authz.WithMembershipOnce(authz.WithViewerReads(ctx))
	out := make(map[string]eventChat, len(rows))
	for id, row := range rows {
		if _, denied := authz.ReadChatAccess(reads, userID, row); denied != nil {
			out[id] = eventChat{hidden: true}
			continue
		}
		out[id] = eventChat{id: id, title: row.Title}
	}
	return out, nil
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
		GrantId: e.GrantID, Reason: e.Reason, PersonDeleted: e.PersonDeleted,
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
