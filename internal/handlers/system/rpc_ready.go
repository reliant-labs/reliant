package system

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Ready returns the readiness status of the service.
//
// It is public and unauthenticated, so a failing dependency is named with a
// fixed word ("db: unavailable"), never its error text, which can carry hosts
// and addresses: the error is logged here instead.
func (s *Service) Ready(
	ctx context.Context,
	req *connect.Request[reliantv1.ReadyRequest],
) (*connect.Response[reliantv1.ReadyResponse], error) {
	var failures []string

	// Check database connectivity
	if s.deps.Repo != nil {
		if err := s.deps.Repo.Ping(ctx); err != nil {
			logging.WarnContext(ctx, "Ready: database ping failed", "error", err)
			failures = append(failures, "db: unavailable")
		}
	}

	// Check Temporal connectivity
	if s.deps.Temporal != nil {
		_, err := s.deps.Temporal.CheckHealth(ctx, &client.CheckHealthRequest{})
		if err != nil {
			logging.WarnContext(ctx, "Ready: Temporal health check failed", "error", err)
			failures = append(failures, "temporal: unavailable")
		}
	}

	// Check NATS connectivity
	if s.deps.NATSConnected != nil && !s.deps.NATSConnected() {
		failures = append(failures, "nats: disconnected")
	}

	// Check streaming hub connectivity
	if s.deps.StreamingHub != nil && !s.deps.StreamingHub.IsConnected() {
		failures = append(failures, "nats-streaming: disconnected")
	}

	status := "ready"
	if len(failures) > 0 {
		status = "not_ready: " + strings.Join(failures, "; ")
	}

	resp := &reliantv1.ReadyResponse{
		Status:    status,
		Timestamp: time.Now().UTC().Unix(),
	}
	return connect.NewResponse(resp), nil
}
