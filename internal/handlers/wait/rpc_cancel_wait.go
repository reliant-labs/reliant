package wait

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CancelWait implements the CancelWait RPC. It refuses until the waits
// service lands: serving waits needs its chat-access checks (a wait is read
// as its chat is), which a generated CRUD read would not make.
func (s *Service) CancelWait(
	_ context.Context,
	_ *connect.Request[pb.CancelWaitRequest],
) (*connect.Response[pb.CancelWaitResponse], error) {
	return nil, svcerr.Unimplemented("CancelWait is not available yet")
}
