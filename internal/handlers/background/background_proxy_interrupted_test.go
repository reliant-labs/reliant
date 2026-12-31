// Copyright (c) 2026 Reliant Labs
package background

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/errclass"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// interruptedCommandRouter answers every daemon command the way
// NATSDaemonRouter does when the machine's stream closed under it.
type interruptedCommandRouter struct {
	toolexectest.Stub
}

func (*interruptedCommandRouter) SendDaemonCommand(_ context.Context, _, commandType string, _ []byte, _ int32) ([]byte, error) {
	return nil, fmt.Errorf("daemon command %q failed: %w", commandType, toolexec.ErrDaemonConnectionInterrupted)
}

// Issue 9a44734d (prod, 2026-12-22): a machine reconnected while exec.bg_list
// was in flight, and ListProcesses answered Internal at ERROR. The other end
// went away: Unavailable with the daemon_interrupted reason, below ERROR.
func TestBackgroundProxy_DroppedConnectionIsUnavailableNotInternal(t *testing.T) {
	svc := NewTestBackground(t, WithBackgroundDeps(Deps{
		Logger: testkit.DiscardLogger(), Config: &config.Config{}, Router: &interruptedCommandRouter{},
	}))
	rec := &levelRecorder{}
	// As internal/grpc/user_chain.go wires the RPC edge.
	handler := observe.LoggingInterceptor(slog.New(rec), observe.WithErrorClassifier(errclass.Library)).WrapUnary(
		func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			return svc.ListProcesses(ctx, req.(*connect.Request[reliantv1.ListBackgroundProcessesRequest]))
		})

	_, err := handler(AuthedContext(t), connect.NewRequest(&reliantv1.ListBackgroundProcessesRequest{}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
	assert.Equal(t, errreason.DaemonInterrupted, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
	assert.False(t, errclass.IsServerError(err))
	require.Len(t, rec.levels, 1)
	assert.Less(t, rec.levels[0], slog.LevelError)
}
