// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/db"
)

// A cancel and a move to the background come from another process than the one
// running the call. They go to the machine the call's row names, not to the
// user's default one, and to no machine at all when that one is away.
func TestToolCallSignals_GoToTheMachineTheCallNames(t *testing.T) {
	nc := startPayloadTestNATS(t)
	records := &fakeDaemonRecords{
		daemons:  []*db.Daemon{{ID: "laptop", UserID: "u", IsDefault: true}, {ID: "ci-box", UserID: "u"}, {ID: "away", UserID: "u"}},
		attached: []string{"laptop", "ci-box"},
	}
	// The liveness query needs a NATS answer first; without a responder the
	// machine is not connected, whatever the records say.
	respondOnline(t, nc, "laptop")
	respondOnline(t, nc, "ci-box")
	router := NewNATSDaemonRouter(nc, WithDatabase(records))

	for signal, send := range map[string]func(ctx context.Context) error{
		"cancel":     func(ctx context.Context) error { return router.SendToolExecutionCancel(ctx, "u", "tc-1", "stop") },
		"background": func(ctx context.Context) error { return router.SendToolExecutionBackground(ctx, "u", "tc-1", "tc-1") },
	} {
		t.Run(signal, func(t *testing.T) {
			got := make(chan *nats.Msg, 8)
			sub, err := nc.ChanSubscribe("tools."+signal+".u.*", got)
			require.NoError(t, err)
			t.Cleanup(func() { _ = sub.Unsubscribe() })
			next := func() string {
				t.Helper()
				require.NoError(t, nc.Flush())
				select {
				case msg := <-got:
					return msg.Subject
				case <-time.After(200 * time.Millisecond):
					return ""
				}
			}

			require.NoError(t, send(callmachine.With(context.Background(), "ci-box")))
			assert.Equal(t, "tools."+signal+".u.ci-box", next())

			err = send(callmachine.With(context.Background(), "away"))
			assert.True(t, callmachine.IsNotConnected(err), "err = %v", err)
			assert.Empty(t, next(), "a signal for a machine that is away must reach no other machine")

			err = send(callmachine.With(context.Background(), "someone-elses"))
			assert.True(t, callmachine.IsNotConnected(err), "err = %v", err)
			assert.Empty(t, next())

			require.NoError(t, send(callmachine.With(context.Background(), "")))
			assert.Equal(t, "tools."+signal+".u.laptop", next(), "a row without a machine: the default, as before")
		})
	}
}
