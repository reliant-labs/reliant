package engine_run

import (
	"context"
	"time"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The stream's timing. Variables only so a test can shorten them.
var (
	// pollInterval is how often a caught-up stream reads the log again.
	pollInterval = time.Second
	// heartbeatInterval is how long a stream stays silent before it sends a
	// heartbeat, and how often a caught-up stream checks whether its run has
	// ended without a terminal event reaching the log.
	heartbeatInterval = 15 * time.Second
	// maxStreamDuration ends a stream that is still open: the reader
	// reconnects from its last seq, and no connection is held forever.
	maxStreamDuration = 30 * time.Minute
)

// streamPage is how many events one read of the log takes.
const streamPage = 500

// StreamRunEvents streams runID's event log from after_seq (internal/runlog,
// which checks the caller owns the run, on every read), then follows it. It
// ends after the run's terminal event, when the run has ended and the log is
// caught up, at maxStreamDuration, or when the caller goes away.
func (s *Service) StreamRunEvents(
	ctx context.Context,
	req *connect.Request[pb.StreamRunEventsRequest],
	stream *connect.ServerStream[pb.StreamRunEventsResponse],
) error {
	userID, orgID, err := s.admit(ctx)
	if err != nil {
		return err
	}
	if err := validate(req.Msg); err != nil {
		return err
	}
	runID := req.Msg.GetRunId()
	// The same read GetRun makes first: a run of another org is NotFound
	// before a single event is read.
	if _, err := s.readRun(ctx, orgID, runID); err != nil {
		return err
	}

	after := req.Msg.GetAfterSeq()
	deadline := time.Now().Add(maxStreamDuration)
	lastSent := time.Now()
	lastCheck := time.Now()
	for {
		events, err := s.deps.Events.Events(ctx, userID, runID, after, streamPage)
		if err != nil {
			return err
		}
		for _, e := range events {
			if err := stream.Send(&pb.StreamRunEventsResponse{Kind: &pb.StreamRunEventsResponse_Event{Event: eventToProto(e)}}); err != nil {
				return err
			}
			after, lastSent = e.Seq, time.Now()
			if isTerminalEvent(e.Type) {
				return nil
			}
		}
		if len(events) == streamPage {
			continue // more is waiting: read on without pausing
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pollInterval):
		}
		if time.Since(lastSent) >= heartbeatInterval {
			if err := stream.Send(&pb.StreamRunEventsResponse{Kind: &pb.StreamRunEventsResponse_Heartbeat{Heartbeat: &pb.Heartbeat{LastSeq: after}}}); err != nil {
				return err
			}
			lastSent = time.Now()
		}
		if time.Since(lastCheck) >= heartbeatInterval {
			// A run whose terminal event never reached the log (a gap in
			// the projection, dev-docs/design/run-event-log.md) still ends
			// its stream: once it has ended and one more read is empty.
			lastCheck = time.Now()
			run, err := s.readRun(ctx, orgID, runID)
			if err != nil {
				return err
			}
			if isTerminal(run.GetStatus()) {
				tail, err := s.deps.Events.Events(ctx, userID, runID, after, streamPage)
				if err != nil {
					return err
				}
				if len(tail) == 0 {
					return nil
				}
			}
		}
	}
}

// isTerminalEvent reports the run.* events after which a run writes nothing.
func isTerminalEvent(t core.RunLogEventType) bool {
	switch t {
	case core.RunLogRunCompleted, core.RunLogRunFailed, core.RunLogRunCanceled:
		return true
	}
	return false
}
