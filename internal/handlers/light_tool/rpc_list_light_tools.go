package light_tool

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// ListLightTools lists the tools the caller's chat can use now, or one they
// start in a project would, in the order to offer them, with the instructions
// that go with them.
func (s *Service) ListLightTools(
	ctx context.Context,
	req *connect.Request[pb.ListLightToolsRequest],
) (*connect.Response[pb.ListLightToolsResponse], error) {
	userID, chatID, projectID := auth.MustGetUserID(ctx), req.Msg.GetChatId(), req.Msg.GetProjectId()
	if (chatID == "") == (projectID == "") {
		return nil, svcerr.InvalidArgument("exactly one of chat_id and project_id is required")
	}
	var sc scope
	var err error
	if chatID != "" {
		sc, err = s.openScope(ctx, userID, chatID)
	} else {
		sc, err = s.openProjectScope(ctx, userID, projectID, req.Msg.GetOrgId())
	}
	if err != nil {
		return nil, err
	}
	noMemory := s.excludesMemory(ctx, sc)
	about := make(chan string, 1)
	if noMemory {
		about <- ""
	} else {
		// Read beside the apps, not after them: a call waits for this list.
		go func() { about <- s.callContext(ctx, sc) }()
	}
	access := s.access(ctx, sc)
	out := &pb.ListLightToolsResponse{Instructions: instructionsFor(access, sc), UntrustedNotice: untrustedNotice, SeenByOthers: sc.shared, Context: <-about}
	for _, t := range catalog {
		if access[t.app] == httpaction.AccessUsable && (!t.memory || !noMemory) && (!t.personal() || !sc.shared) && (!t.ofProject || !sc.general) {
			out.Tools = append(out.Tools, t.proto(sc))
		}
	}
	return connect.NewResponse(out), nil
}
