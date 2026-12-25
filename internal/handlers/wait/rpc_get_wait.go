package wait

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWait implements the GetWait RPC. It refuses until the waits
// service lands: serving waits needs its chat-access checks (a wait is read
// as its chat is), which a generated CRUD read would not make.
func (s *Service) GetWait(
	_ context.Context,
	_ *connect.Request[pb.GetWaitRequest],
) (*connect.Response[pb.GetWaitResponse], error) {
	return nil, svcerr.Unimplemented("GetWait is not available yet")
}
