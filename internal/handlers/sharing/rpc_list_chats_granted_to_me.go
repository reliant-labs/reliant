package sharing

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatproto"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListChatsGrantedToMe lists the chats the caller was invited to in an org
// they are a live member of: the store's rows from their grants, then the
// viewer rule per row (a person, a live member, no credential bound
// elsewhere, a grant still held on a private chat), each in the viewer's
// shape. A project the caller cannot read is never named. It is empty while
// chat collaboration is off, when nobody can be invited and an invited
// member can do nothing with the chat but read it.
func (s *Service) ListChatsGrantedToMe(
	ctx context.Context,
	req *connect.Request[pb.ListChatsGrantedToMeRequest],
) (*connect.Response[pb.ListChatsGrantedToMeResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if err := auth.RequirePerson(ctx, "read the chats you were invited to"); err != nil {
		return nil, err
	}
	org, err := s.sharedOrg(ctx, userID, req.Msg.OrgId)
	if err != nil {
		return nil, err
	}
	out := &pb.ListChatsGrantedToMeResponse{Chats: []*pb.Chat{}}
	if org == "" || !GrantsAllowed(s.deps.Collaboration) {
		return connect.NewResponse(out), nil
	}
	limit, offset := page(req.Msg.GetLimit(), req.Msg.GetOffset())
	chats, err := s.deps.Members.ListChatsGrantedTo(ctx, core.GrantedChatFilters{
		OrgID: org, ViewerUserID: userID, Limit: limit, Offset: offset,
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the chats you were invited to"))
	}
	// The rows' project grants are read once, for the whole page.
	ctx = authz.PrefetchChatProjectGrants(authz.WithViewerReads(ctx), userID, chats)
	for _, c := range chats {
		access, err := authz.ReadChatAccess(ctx, userID, c)
		if err != nil || !access.Viewer() {
			continue
		}
		row := chatproto.ForMember(chatproto.Chat(c), access.Role(), authz.ChatReadsProject(ctx, userID, c))
		// A member who may write here reads a wait by its reason code, as
		// GetChat answers them, never the owner's provider or its limits.
		if access.AtLeast(authz.AccessReply) {
			row = chatproto.ForReplyingMember(row)
		}
		out.Chats = append(out.Chats, row)
	}
	return connect.NewResponse(out), nil
}
