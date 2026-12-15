package engine_run_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
)

// A caught-up stream follows the log: it sends events as they are written,
// a heartbeat while none is, and ends once the run has ended, even when its
// terminal event never reached the log.
func TestStreamRunEventsFollowsTheRun(t *testing.T) { //nolint:paralleltest // swaps the stream's timing
	engine_run.SetStreamTimingForTest(t, 5*time.Millisecond, 20*time.Millisecond, time.Minute)
	f := newFixture(t, orgA, orgA)
	f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
	s, err := f.client(t).StreamRunEvents(engine_run.AuthedContext(t), connect.NewRequest(&pb.StreamRunEventsRequest{RunId: "seeded"}))
	require.NoError(t, err)

	require.True(t, s.Receive())
	require.Equal(t, int64(1), s.Msg().GetEvent().GetSeq())

	// Nothing new: a heartbeat at the last seq.
	require.True(t, s.Receive())
	require.Equal(t, int64(1), s.Msg().GetHeartbeat().GetLastSeq())

	// A new event is sent as it is written.
	f.mu.Lock()
	f.log["seeded"] = append(f.log["seeded"], core.RunLogEvent{RunID: "seeded", Seq: 2, Type: core.RunLogNodeStarted, Version: 1})
	f.mu.Unlock()
	for s.Receive() {
		if e := s.Msg().GetEvent(); e != nil {
			require.Equal(t, int64(2), e.GetSeq())
			break
		}
	}

	// The run ends with no terminal event in the log: the stream ends too.
	f.mu.Lock()
	f.v1["seeded"].State, f.v1["seeded"].StopReason = reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED, reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_FAILED
	f.mu.Unlock()
	for s.Receive() {
		require.Nil(t, s.Msg().GetEvent(), "no event after seq 2")
	}
	require.NoError(t, s.Err())
}
