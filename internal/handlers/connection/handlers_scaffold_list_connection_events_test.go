package connection_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	connection "github.com/reliant-labs/reliant/internal/handlers/connection"
)

// connection_test.go covers the audit trail against a real database; these
// rows need none.
func TestListConnectionEvents_Generated(t *testing.T) {
	t.Parallel()

	// The caller owns no connection.
	svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Chats: &connection.StubChats{}, Connections: &connection.StubConnections{
		QueryEventsFunc: func(context.Context, string, string, core.ConnectionEventFilter) ([]core.ConnectionEvent, error) {
			return nil, &connections.Error{Code: connections.CodeNotFound, Message: "connection not found"}
		},
	}}))

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListConnectionEventsRequest, pb.ListConnectionEventsResponse]{
		{
			Name:    "a caller without a user is unauthenticated",
			Req:     connect.NewRequest(&pb.ListConnectionEventsRequest{Id: "c-1"}),
			Ctx:     context.Background(),
			WantErr: connect.CodeUnauthenticated,
		},
		{
			Name:    "a connection the caller does not own is not found",
			Req:     connect.NewRequest(&pb.ListConnectionEventsRequest{Id: "c-1"}),
			Ctx:     connection.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
	}, svc.ListConnectionEvents)
}
