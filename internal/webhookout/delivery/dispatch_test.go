package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
)

// The server accepts the start, but its response never reaches the relay.
type lostResponseStarter struct {
	fakeStarter
	lose bool
}

func (s *lostResponseStarter) ExecuteWorkflow(ctx context.Context, o client.StartWorkflowOptions, w any, args ...any) (client.WorkflowRun, error) {
	run, err := s.fakeStarter.ExecuteWorkflow(ctx, o, w, args...)
	if err == nil && s.lose {
		s.lose = false
		return nil, context.DeadlineExceeded
	}
	return run, err
}

type crashBeforeAck struct {
	*memStore
	crash bool
}

func (s *crashBeforeAck) AckWebhookDispatch(ctx context.Context, id string, generation int64) error {
	if s.crash {
		s.crash = false
		return context.Canceled
	}
	return s.memStore.AckWebhookDispatch(ctx, id, generation)
}

func TestDispatchRecovery(t *testing.T) {
	for _, failure := range []string{"lost response", "crash before ack"} {
		t.Run(failure, func(t *testing.T) {
			ctx := context.Background()
			m := newMemStore()
			m.deliveries["d"] = &core.WebhookDelivery{ID: "d", Status: core.WebhookDeliveryPending, DispatchGeneration: 1, DispatchPending: true}
			s := &crashBeforeAck{memStore: m, crash: failure == "crash before ack"}
			starts := &lostResponseStarter{lose: failure == "lost response"}
			relay := NewRelay(m, m, s, starts, "queue")
			_, err := relay.RelayOnce(ctx)
			require.Error(t, err)
			require.True(t, m.deliveries["d"].DispatchPending)
			require.Len(t, starts.started, 1)
			// A replacement process retries the same deterministic workflow identity.
			relay = NewRelay(m, m, s, starts, "queue")
			_, err = relay.RelayOnce(ctx)
			require.NoError(t, err)
			require.False(t, m.deliveries["d"].DispatchPending)
			require.Len(t, starts.started, 1)
			m.deliveries["d"].DispatchGeneration = 2
			m.deliveries["d"].DispatchPending = true
			require.NoError(t, m.AckWebhookDispatch(ctx, "d", 1))
			require.NoError(t, m.FailWebhookDeliveryGeneration(ctx, "d", 1, "stale", time.Time{}))
			_, err = m.RecordWebhookDeliveryAttempt(ctx, core.WebhookDeliveryAttempt{DeliveryID: "d", DispatchGeneration: 1, Succeeded: true})
			require.ErrorIs(t, err, core.ErrWebhookDeliveryNotFound)
			require.Equal(t, core.WebhookDeliveryPending, m.deliveries["d"].Status)
			require.True(t, m.deliveries["d"].DispatchPending)
			_, err = relay.RelayOnce(ctx)
			require.NoError(t, err)
			require.Len(t, starts.started, 2, "a new generation gets its own workflow")
			require.False(t, m.deliveries["d"].DispatchPending)
		})
	}
}
