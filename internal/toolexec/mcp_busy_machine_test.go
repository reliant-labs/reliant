package toolexec

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// busyMCPRouter is a machine that refuses the commands in refuse the way a
// daemon does while it finalizes a worktree's removal, and answers the rest.
type busyMCPRouter struct {
	routerStub
	refuse   map[string]bool
	commands []string
}

func (r *busyMCPRouter) SendDaemonCommand(_ context.Context, _ string, commandType string, _ []byte, _ int32) ([]byte, error) {
	r.commands = append(r.commands, commandType)
	if r.refuse[commandType] {
		return nil, DaemonReportedFailure(commandType, ErrRecoveryFinalizing.Error())
	}
	switch commandType {
	case "mcp.ensure_loaded":
		return []byte(`{"loaded_servers":["docs"],"failed_servers":[]}`), nil
	case "mcp.server_status":
		return []byte(`{"servers":[{"name":"docs"}]}`), nil
	}
	return []byte(`{"tools":[{"name":"search"}]}`), nil
}

// busyMachineTurns is a runtime over router on a clock the test moves.
func busyMachineTurns(router DaemonRouter) (*daemonMCPRuntime, *time.Time) {
	now := time.Unix(1_700_000_000, 0)
	loads := newMCPLoads()
	loads.now = func() time.Time { return now }
	return &daemonMCPRuntime{router: router, userID: "user-1", loads: loads}, &now
}

// "Busy with a clean-up, retry" is an answer, not a machine that does not
// answer: the turn goes on at once, the next few seconds send nothing, and the
// first turn after them gets the servers. It used to leave the machine alone
// for the two minutes of the failure cooldown.
func TestDaemonMCPRuntime_BusyMachineIsAskedAgainAfterSeconds(t *testing.T) {
	// A budget the test would never sit out: the result below can only be the
	// refusal itself.
	shortMCPLoadBudget(t, time.Hour)
	router := &busyMCPRouter{refuse: map[string]bool{"mcp.ensure_loaded": true}}
	turn, now := busyMachineTurns(router)

	result := turn.EnsureProjectServersLoaded(context.Background(), "/proj")
	require.True(t, result.HasFailures())
	require.ErrorIs(t, result.Errors["/proj"], ErrRecoveryFinalizing)

	*now = now.Add(4 * time.Second)
	result = turn.EnsureProjectServersLoaded(context.Background(), "/proj")
	require.True(t, result.HasFailures())
	require.NotErrorIs(t, result.Errors["/proj"], errMCPMachineUnresponsive)
	_, err := turn.ListProjectTools("/proj")
	require.Error(t, err, "the error is what makes the caller keep its last good list")
	require.NotErrorIs(t, err, errMCPMachineUnresponsive)
	require.Equal(t, []string{"mcp.ensure_loaded"}, router.commands, "the machine was asked again within the pause")

	*now = now.Add(time.Second)
	router.refuse = nil
	result = turn.EnsureProjectServersLoaded(context.Background(), "/proj")
	assert.False(t, result.HasFailures(), "the machine was left alone past the pause: %v", result.Errors)
	assert.Equal(t, []string{"docs"}, result.LoadedServers)
	listed, err := turn.ListProjectTools("/proj")
	require.NoError(t, err)
	assert.Len(t, listed["docs"], 1)
}

// The refusal can meet any of a turn's commands; the pause holds for all.
func TestDaemonMCPRuntime_BusyListingPausesTheNextTurnToo(t *testing.T) {
	for _, refused := range []string{"mcp.server_status", "mcp.list_tools"} {
		t.Run(refused, func(t *testing.T) {
			router := &busyMCPRouter{refuse: map[string]bool{refused: true}}
			turn, now := busyMachineTurns(router)

			require.False(t, turn.EnsureProjectServersLoaded(context.Background(), "/proj").HasFailures())
			_, err := turn.ListProjectTools("/proj")
			require.ErrorIs(t, err, ErrRecoveryFinalizing)
			asked := len(router.commands)

			require.True(t, turn.EnsureProjectServersLoaded(context.Background(), "/proj").HasFailures())
			require.Len(t, router.commands, asked, "the machine was asked again within the pause")

			*now = now.Add(5 * time.Second)
			router.refuse = nil
			require.False(t, turn.EnsureProjectServersLoaded(context.Background(), "/proj").HasFailures())
			_, err = turn.ListProjectTools("/proj")
			require.NoError(t, err)
		})
	}
}
