package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// ListChats lists the caller's non-archived chats: in one project, in the
// union of project_id and project_ids (the sidebar's multi-project filter), or
// across all of their projects when both are empty (the sidebar's "All
// projects" view), or the chats started on one project group
// (project_group_id, the sidebar's group section). kind narrows any of them to
// text or phone chats. Chats are filtered by owner in every case.
//
// It pages (chatPage) from the most recently active chat to the least, and
// then through the chats active since the first page.
func (s *Service) ListChats(
	ctx context.Context,
	req *connect.Request[reliantv1.ListChatsRequest],
) (*connect.Response[reliantv1.ListChatsResponse], error) {
	userID := auth.MustGetUserID(ctx)

	limit := int(100)
	if req.Msg.Limit != nil && *req.Msg.Limit > 0 {
		limit = int(*req.Msg.Limit)
	}

	var projectID *string
	if req.Msg.ProjectId != "" {
		projectID = &req.Msg.ProjectId
	}
	if err := validListProjectIDs(req.Msg.ProjectIds); err != nil {
		return nil, err
	}
	var group *string
	if id := req.Msg.GetProjectGroupId(); id != "" {
		group = &id
	}
	if group != nil && (projectID != nil || len(req.Msg.ProjectIds) > 0) {
		// A group chat lives under its group: its primary project is a v1
		// compatibility detail, so no project narrows a group's list.
		return nil, svcerr.InvalidArgument("project_group_id cannot be combined with project_id or project_ids")
	}
	if err := validChatKind(req.Msg.GetKind()); err != nil {
		return nil, err
	}
	page, err := decodeChatPage(req.Msg.GetPageToken())
	if err != nil {
		return nil, svcerr.InvalidArgument("invalid page_token")
	}
	scope, err := s.listScope(ctx, userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	filters := db.ChatFilters{
		Kind:            req.Msg.GetKind(),
		UserID:          userID,
		ProjectID:       projectID,
		ProjectIDs:      req.Msg.ProjectIds,
		Org:             scope,
		Limit:           limit + 1, // one more says whether another page follows
		AppName:         appNameFilter(req.Msg.AppName),
		ProjectGroupID:  group,
		ExcludeArchived: true,
		// The chat list holds conversations: USER-origin chats and adopted
		// runs. Every other run lists under Runs (RunService.ListRuns).
		SidebarOnly: true,
	}

	filters.Before, filters.Since = page.before, page.since

	ctx = authz.WithMembershipOnce(ctx)
	chats, err := s.readableChats(ctx, filters)
	if err != nil {
		return nil, err
	}
	// The page and its token are cut from chats the caller may read: neither
	// may tell of another, such as one of an org they have left.
	more := len(chats) > limit
	if more {
		chats = chats[:limit]
	}
	next := page.next(chats, more)

	// The background reconciler repairs stale DB status against Temporal.
	protoChats := make([]*reliantv1.Chat, len(chats))
	for i, c := range chats {
		protoChats[i] = chatToProto(c)
	}
	// A group's list carries the main workspaces of its chats' projects
	// only; with no chats it has none (an empty project list is every one).
	var mainWorktrees []*reliantv1.WorktreeSummary
	projects := filters.Projects()
	if group != nil {
		projects = projectsOfChats(chats)
	}
	if group == nil || len(projects) > 0 {
		mainWorktrees = s.attachWorktrees(ctx, userID, projects, scope, chats, protoChats)
	}

	// Get latest user update sequence for stream sync —
	// the frontend uses this to connect the streaming RPC without redundant event replay.
	latestSeq, err := s.deps.Repo.GetLatestUserUpdateSequence(ctx, userID)
	if err != nil {
		// Non-fatal: log and return 0 so the frontend falls back to full replay
		logging.WarnContext(ctx, "Failed to get latest user update sequence", "error", err, "userID", userID)
	}

	return connect.NewResponse(&reliantv1.ListChatsResponse{
		Chats:                  protoChats,
		Total:                  int32(len(protoChats)),
		LastUserUpdateSequence: latestSeq,
		MainWorktrees:          mainWorktrees,
		NextPageToken:          next,
	}), nil
}

// maxListedOrgs bounds the orgs one list asks membership of.
const maxListedOrgs = 100

// readableChats lists the chats of filters that their owner may read, up to its
// limit. Whether an owner may read a chat follows from its org alone (authz), so
// when a read holds a denied chat, the list is read once more from the orgs that
// are not denied: two reads at most, however many chats are denied.
func (s *Service) readableChats(ctx context.Context, filters db.ChatFilters) ([]*db.Chat, error) {
	for {
		rows, err := s.chatLists().ListChats(ctx, filters)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list chats"))
		}
		chats := authz.Visible(ctx, filters.UserID, rows, authz.CanReadChat[*db.Chat])
		if len(chats) == len(rows) || filters.Orgs != nil {
			return chats, nil
		}
		if filters.Orgs, err = s.readableOrgs(ctx, filters); err != nil {
			return nil, err
		}
	}
}

// readableOrgs is which orgs of the owner's chats, within the list's, the owner
// may read chats of.
//
// When an org's membership cannot be checked the list fails, as one that names
// the org does (listScope). Leaving the org out would make the list look whole,
// and the pages after it would never come back to the chats left out.
func (s *Service) readableOrgs(ctx context.Context, filters db.ChatFilters) (*core.ChatOrgs, error) {
	orgIDs, err := s.chatLists().ListChatOrgs(ctx, filters.UserID, maxListedOrgs+1)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list chats"))
	}
	if len(orgIDs) > maxListedOrgs {
		return nil, svcerr.FailedPrecondition(fmt.Sprintf("your chats are in more than %d organizations; list one at a time with org_id", maxListedOrgs))
	}
	readable := func(orgID *string) (bool, error) {
		if !filters.Org.Includes(orgID) {
			return false, nil
		}
		_, err := authz.ReadChatAccess(ctx, filters.UserID, &db.Chat{UserID: filters.UserID, OrgID: orgID})
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return false, orgs.LookupFailed(ctx, "could not verify the organization; try again", err)
		}
		return err == nil, nil
	}
	out := &core.ChatOrgs{}
	if out.Unassigned, err = readable(nil); err != nil {
		return nil, err
	}
	for _, id := range orgIDs {
		ok, err := readable(&id)
		if err != nil {
			return nil, err
		}
		if ok {
			out.IDs = append(out.IDs, id)
		}
	}
	return out, nil
}

// chatPageOverlap is how far below the first page's newest chat the pages of
// chats active since then begin. A chat's last_active is taken before its write
// commits, on whichever server writes it, so one can land a little below a
// newer one already listed.
const chatPageOverlap = time.Minute

// chatPage is a position in a paged chat list, which moves while it is read: a
// chat that becomes active leaves the pages below for the top. So a reader goes
// down to the end, and then up from where the list began, over the chats active
// since. One that moves again meanwhile moves ahead of the reader, so none is
// missed; some come twice. The zero value is the first page.
type chatPage struct {
	// before is the last chat listed on the way down, and top the first page's
	// newest activity.
	before *core.ChatCursor
	top    time.Time
	// since is the last chat listed on the way up.
	since *core.ChatCursor
}

// next is the token of the page after this one, which listed chats; "" when
// there is none. more says whether the store had further rows this way.
func (p chatPage) next(chats []*db.Chat, more bool) string {
	var last *core.ChatCursor
	if n := len(chats); n > 0 {
		last = &core.ChatCursor{LastActive: chats[n-1].LastActive, ChatID: chats[n-1].ID}
	}
	switch {
	case more && p.since != nil:
		return chatPage{since: last}.encode()
	case more && p.before != nil:
		return chatPage{before: last, top: p.top}.encode()
	case more:
		return chatPage{before: last, top: chats[0].LastActive}.encode()
	case p.before != nil:
		return chatPage{since: &core.ChatCursor{LastActive: p.top.Add(-chatPageOverlap)}}.encode()
	}
	return ""
}

func (p chatPage) encode() string {
	var raw string
	if p.since != nil {
		raw = fmt.Sprintf("up|0|%d|%s", p.since.LastActive.UnixMicro(), p.since.ChatID)
	} else {
		raw = fmt.Sprintf("down|%d|%d|%s", p.top.UnixMicro(), p.before.LastActive.UnixMicro(), p.before.ChatID)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeChatPage reads a page token; none is the first page.
func decodeChatPage(token string) (chatPage, error) {
	if token == "" {
		return chatPage{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return chatPage{}, err
	}
	parts := strings.SplitN(string(raw), "|", 4)
	if len(parts) != 4 {
		return chatPage{}, errors.New("malformed page token")
	}
	top, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return chatPage{}, err
	}
	at, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return chatPage{}, err
	}
	cursor := &core.ChatCursor{LastActive: time.UnixMicro(at).UTC(), ChatID: parts[3]}
	switch parts[0] {
	case "up":
		return chatPage{since: cursor}, nil
	case "down":
		return chatPage{before: cursor, top: time.UnixMicro(top).UTC()}, nil
	}
	return chatPage{}, errors.New("malformed page token")
}

// projectsOfChats is the projects of chats (Chat.project_id), each once, in
// list order.
func projectsOfChats(chats []*db.Chat) []string {
	seen := make(map[string]struct{}, len(chats))
	out := make([]string, 0, len(chats))
	for _, c := range chats {
		if _, dup := seen[c.ProjectID]; dup || c.ProjectID == "" {
			continue
		}
		seen[c.ProjectID] = struct{}{}
		out = append(out, c.ProjectID)
	}
	return out
}

// validChatKind refuses a kind this build does not know: narrowing by it would
// be a guess.
func validChatKind(kind core.ChatKind) error {
	switch kind {
	case core.ChatKindAny, core.ChatKindText, core.ChatKindPhone:
		return nil
	}
	return svcerr.InvalidArgument("unknown kind of chat")
}

// validListProjectIDs refuses a project_ids list longer than
// core.MaxListProjectIDs, or one naming an empty id. An id the caller cannot
// read is not refused: it lists nothing, like such a project_id.
func validListProjectIDs(ids []string) error {
	if len(ids) > core.MaxListProjectIDs {
		return svcerr.InvalidArgument(fmt.Sprintf("project_ids names %d projects; at most %d", len(ids), core.MaxListProjectIDs))
	}
	for _, id := range ids {
		if id == "" {
			return svcerr.InvalidArgument("project_ids must not name an empty project id")
		}
	}
	return nil
}
