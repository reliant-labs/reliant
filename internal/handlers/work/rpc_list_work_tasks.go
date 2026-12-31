package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkTasks implements the ListWorkTasks RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ListWorkTasks
func (s *Service) ListWorkTasks(
	ctx context.Context,
	req *connect.Request[pb.ListWorkTasksRequest],
) (*connect.Response[pb.ListWorkTasksResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListWorkTasks"))
}
