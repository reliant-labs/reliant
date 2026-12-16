// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/reliant-labs/reliant/internal/logging"
)

// A tool call outlives the gateway stream it was sent on.
//
// The daemon runs every tool request independently of the stream that carried
// it, so a stream that drops — a daemon-gateway rollout, a network blip, a
// gateway replica that crashed — does not stop the work. What it used to stop
// was the RESULT: the only thing waiting for it was the gateway replica that
// forwarded the request, keyed by request id on that one stream, and when the
// stream died that waiter answered "connection interrupted, outcome unknown"
// and went away. Every gateway rollout failed every in-flight call that way
// (prod, 3.5 days: ~20 rollouts, ~85 interrupted calls), including a
// 20-minute shell_wait that was going to succeed.
//
// Now the result has an address that does not depend on any one stream:
//
//   - The worker sends each tools.request.sync with its reply subject set to
//     tools.result.{userID}.{daemonID}.{requestID} and listens there, instead
//     of on a private inbox only the forwarding gateway knows.
//   - The daemon keeps every tool result until a gateway acknowledges it
//     (ToolResultAck), and sends unacknowledged results again over each new
//     stream.
//   - A gateway that receives a result with no local waiter — the request was
//     forwarded by another replica, or by an earlier stream of its own —
//     publishes it to that subject (ToolResultPublisher) and only then
//     acknowledges it.
//   - A worker told the stream dropped does not fail the call: it waits for
//     the daemon to come back, asks it what became of the request
//     (ToolStatusCommand), and keeps waiting for the result while the daemon
//     says it is running or holds the answer (awaitRedelivery).
//
// The call fails only when its own timeout passes, when the daemon does not
// come back within InFlightReconnectGrace, or when the daemon that comes back no
// longer knows the request — it restarted, and everything it was running died
// with it. Duplicates are harmless by construction: a result is the same bytes
// however many times it is sent, the worker takes the first one and
// unsubscribes, and an ack for a result the daemon no longer holds is ignored.

// toolResultSubjectBase is where a tool request's result is delivered:
// tools.result.{userID}.{daemonID}.{requestID}.
const toolResultSubjectBase = "tools.result"

// toolResultSubject is the subject the result of one tool request is delivered
// on, by whichever gateway the daemon hands it to.
func toolResultSubject(userID, daemonID, requestID string) string {
	return daemonSubject(toolResultSubjectBase, userID, daemonID) + "." + requestID
}

// resultRequestIDPattern is what a request id must look like to become a
// subject token. Request ids are UUIDs minted by the worker (newRequestID),
// but the id on a result comes back from the daemon and is not trusted to be
// one: a '.', '*' or '>' in it would address a different subject.
var resultRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ToolStatusCommand is the daemon command that asks a daemon what became of
// one tool request. Its payload is a ToolStatusRequest and its answer a
// ToolStatusResponse. A daemon answering "completed" also sends the held
// result again, so asking is enough to get a lost delivery retried.
const ToolStatusCommand = "tool.status"

// ToolStatusRequest is ToolStatusCommand's payload.
type ToolStatusRequest struct {
	RequestID string `json:"request_id"`
}

// ToolStatusResponse is ToolStatusCommand's answer.
type ToolStatusResponse struct {
	State ToolRequestState `json:"state"`
	// Resent reports that the daemon sent the request's result again along
	// with this answer. Every daemon that answers tool.status does that for
	// "completed" (and says so here once it knows the field). A daemon that
	// retains a delivered run step's result for a while
	// (daemonruntime.resultRetainTTL) also does it for "delivered", and only
	// this field tells the two "delivered"s apart: from a daemon that never
	// sets it, "delivered" means the result is gone.
	Resent bool `json:"resent,omitempty"`
}

// ToolRequestState is what a daemon knows about one tool request.
type ToolRequestState string

const (
	// ToolRequestRunning: the request is executing.
	ToolRequestRunning ToolRequestState = "running"
	// ToolRequestCompleted: it finished and its result is held, waiting for a
	// gateway to acknowledge it.
	ToolRequestCompleted ToolRequestState = "completed"
	// ToolRequestDelivered: it finished and a gateway acknowledged its result.
	ToolRequestDelivered ToolRequestState = "delivered"
	// ToolRequestUnknown: the daemon has no record of it. For a request it
	// was sent, that means the daemon restarted since — or held the result
	// so long that it gave up on anyone wanting it.
	ToolRequestUnknown ToolRequestState = "unknown"
)

// ToolResultPublisher delivers a tool result to the worker waiting for it, from
// a gateway that has no local waiter for it. The daemon-gateway wires one
// into the tools-daemon service.
type ToolResultPublisher struct {
	nc *nats.Conn
}

// NewToolResultPublisher publishes results on nc.
func NewToolResultPublisher(nc *nats.Conn) *ToolResultPublisher {
	return &ToolResultPublisher{nc: nc}
}

// toolResultFlushTimeout bounds the flush that confirms the NATS server has a
// published result. The daemon forgets a result once it is acknowledged, so
// the acknowledgement must not go out on the strength of bytes still sitting
// in this process's write buffer.
const toolResultFlushTimeout = 5 * time.Second

// PublishToolResult publishes resp to its request's result subject and returns
// once the NATS server has it. A result too large even to chunk is replaced by
// the same structured RESPONSE_TOO_LARGE error the bridge sends. The result
// carries ctx's trace context, which the waiting worker links its dispatch to
// (linkForeignReply).
func (p *ToolResultPublisher) PublishToolResult(ctx context.Context, userID, daemonID string, resp *ToolExecutionResponse) error {
	if p == nil || p.nc == nil {
		return errors.New("no NATS connection to publish tool results on")
	}
	if resp == nil || !resultRequestIDPattern.MatchString(resp.RequestID) {
		return fmt.Errorf("tool result carries an unusable request id")
	}
	subject := toolResultSubject(userID, daemonID, resp.RequestID)
	data, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("marshal tool result: %w", err)
	}
	if _, err := publishReply(ctx, p.nc, subject, data); err != nil {
		if !errors.Is(err, errReplyExceedsAbsoluteCap) {
			return fmt.Errorf("publish tool result: %w", err)
		}
		tooLarge, _ := json.Marshal(oversizeToolResult(resp.RequestID, len(data)))
		if err := publishTraced(ctx, p.nc, subject, tooLarge); err != nil {
			return fmt.Errorf("publish oversize-result error: %w", err)
		}
	}
	flushCtx, cancel := context.WithTimeout(ctx, toolResultFlushTimeout)
	defer cancel()
	if err := p.nc.FlushWithContext(flushCtx); err != nil {
		return fmt.Errorf("flush tool result: %w", err)
	}
	return nil
}

// oversizeToolResult is the result that stands in for one beyond the absolute
// reply cap. Content carries the message because Content is what the model
// reads, and it is what lets the model narrow its request.
func oversizeToolResult(requestID string, size int) *ToolExecutionResponse {
	msg := oversizeNATSPayloadError("tool result", size, maxChunkedReplyBytes, oversizeReplyHint)
	return &ToolExecutionResponse{
		RequestID:    requestID,
		Success:      false,
		IsError:      true,
		Content:      msg,
		ErrorMessage: msg,
		ErrorCode:    "RESPONSE_TOO_LARGE",
	}
}

// Redelivery wait cadence. See awaitRedelivery.
const (
	// toolStatusTimeout bounds one ToolStatusCommand round trip.
	toolStatusTimeout = 10 * time.Second
)

// Redelivery wait cadence that tests shrink. See awaitRedelivery.
var (
	// redeliveryRecheckInterval is how long a worker waits for a result the
	// daemon says is coming before asking again. Asking again is what notices
	// a daemon that restarted after it last answered, and it makes a daemon
	// holding the result send it again.
	redeliveryRecheckInterval = 30 * time.Second
	// statusDeferredInterval is how long a worker waits, taking any result
	// that lands, before asking again a daemon that deferred its answer
	// (statusDeferred).
	statusDeferredInterval = 5 * time.Second
)

// awaitRedelivery waits for the result of a tool request whose daemon stream
// dropped while it was in flight. interrupted is the gateway's report of the
// drop; inbox is the request's result subject, still subscribed.
//
// It never fails the request because a stream dropped. It returns:
//
//   - the result, whenever it arrives, from whichever gateway delivers it;
//   - interrupted (outcome unknown, dispatchFinal) when the daemon does not
//     come back within InFlightReconnectGrace of each drop;
//   - a lost-request report (dispatchInterrupted, so a request that only
//     observes state may be re-sent) when the daemon that came back no longer
//     knows the request — it restarted, and the request died with it. That
//     is reported at once: it is a clean, prompt failure, not a timeout;
//   - a timeout when the request's own deadline passes, as any request would.
func (r *NATSDaemonRouter) awaitRedelivery(
	ctx context.Context, inbox *replyInbox, userID, daemonID string,
	request *ToolExecutionRequest, interrupted *ToolExecutionResponse, deadline time.Time,
) (*ToolExecutionResponse, dispatchOutcome, error) {
	logging.InfoContext(ctx, "[DaemonRouter] daemon stream dropped under a tool request; waiting for its result to be redelivered",
		"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID, "tool", request.ToolName,
		"deadline", deadline)
	return r.followToolResult(ctx, inbox, userID, daemonID, request.RequestID, interrupted, deadline)
}

// followToolResult waits on inbox, requestID's result subject, for the result
// of a request daemonID is running or holds: awaitRedelivery's wait, and
// ReattachToolRequest's. interrupted is what to report, with a note, when the
// result cannot come.
func (r *NATSDaemonRouter) followToolResult(
	ctx context.Context, inbox *replyInbox, userID, daemonID, requestID string,
	interrupted *ToolExecutionResponse, deadline time.Time,
) (*ToolExecutionResponse, dispatchOutcome, error) {
	start := time.Now()
	request := &ToolExecutionRequest{RequestID: requestID}
	delivered := func(resp *ToolExecutionResponse) (*ToolExecutionResponse, dispatchOutcome, error) {
		logging.InfoContext(ctx, "[DaemonRouter] tool result redelivered",
			"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID,
			"waited", time.Since(start).Round(time.Millisecond))
		return resp, dispatchFinal, nil
	}

	for {
		// Nothing can be asked of the daemon, and nothing delivered by it,
		// until a gateway holds its stream again. A result that lands first
		// is taken: the daemon sends held results as soon as it registers.
		msg, reachable, err := r.awaitDaemonOrReply(ctx, inbox, userID, daemonID, earliest(deadline, time.Now().Add(inFlightReconnectGrace)))
		switch {
		case err != nil:
			return nil, dispatchFinal, redeliveryWaitError(ctx, err)
		case msg != nil:
			resp, err := decodeToolReply(msg)
			if err != nil {
				return nil, dispatchFinal, err
			}
			if resp.ErrorCode != ErrorCodeDaemonInterrupted {
				return delivered(resp)
			}
			continue // another drop, reported by a later stream's gateway
		case !reachable:
			if !time.Now().Before(deadline) {
				return nil, dispatchFinal, daemonRequestError("tool request", nats.ErrTimeout)
			}
			logging.InfoContext(ctx, "[DaemonRouter] gave up waiting for a redelivered tool result: the machine did not reconnect",
				"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID,
				"waited", time.Since(start).Round(time.Millisecond))
			return withMessage(interrupted, fmt.Sprintf("%s (the machine did not reconnect within %s)",
				interrupted.ErrorMessage, inFlightReconnectGrace)), dispatchFinal, nil
		}

		state, err := r.toolRequestState(ctx, userID, daemonID, request.RequestID)
		if err != nil && (!errors.Is(err, errDaemonReportedFailure) || statusDeferred(err)) {
			if ctx.Err() != nil {
				return nil, dispatchFinal, redeliveryWaitError(ctx, err)
			}
			// The daemon or its gateway went away again between the probe and
			// the question, or the daemon deferred its answer. Pause before
			// probing again, so a daemon that answers the probe but not the
			// question is not asked in a loop.
			pause := reconnectProbeInterval
			if statusDeferred(err) {
				pause = statusDeferredInterval
				logging.InfoContext(ctx, "[DaemonRouter] the daemon deferred its answer about a tool request; asking again",
					"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID, "error", err)
			} else {
				logging.DebugContext(ctx, "[DaemonRouter] could not ask the daemon about an interrupted tool request; retrying",
					"daemon_id", daemonID, "request_id", request.RequestID, "error", err)
			}
			if resp, done, err := r.nextToolReply(ctx, inbox, earliest(deadline, time.Now().Add(pause))); done {
				if err == nil && resp.ErrorCode != ErrorCodeDaemonInterrupted {
					return delivered(resp)
				}
				if err != nil {
					return nil, dispatchFinal, err
				}
			}
			if !time.Now().Before(deadline) {
				return nil, dispatchFinal, daemonRequestError("tool request", nats.ErrTimeout)
			}
			continue
		}

		if err != nil || state == ToolRequestUnknown {
			// The daemon has no record of the request: it restarted, and the
			// request died with it (or never reached it). Nothing can be on
			// its way — a result the daemon delivered it would still report
			// as delivered — so the loss is reported now, not after a wait.
			// A daemon too old to answer is the same case: it keeps no
			// results to redeliver.
			logging.InfoContext(ctx, "[DaemonRouter] interrupted tool request is lost: the daemon no longer knows it",
				"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID, "status_error", err)
			return lostToolRequest(interrupted, request.RequestID), dispatchInterrupted, nil
		}

		// Running, or finished and on its way: wait for it, and ask again
		// after a while. A delivered result that never arrives was lost by a
		// gateway that died between acknowledging it and passing it on.
		wait := redeliveryRecheckInterval
		resp, done, err := r.nextToolReply(ctx, inbox, earliest(deadline, time.Now().Add(wait)))
		switch {
		case err != nil:
			return nil, dispatchFinal, err
		case done && resp.ErrorCode != ErrorCodeDaemonInterrupted:
			return delivered(resp)
		case !time.Now().Before(deadline):
			return nil, dispatchFinal, daemonRequestError("tool request", nats.ErrTimeout)
		case !done && state == ToolRequestDelivered:
			logging.WarnContext(ctx, "[DaemonRouter] a gateway acknowledged a tool result that never arrived; reporting it lost",
				"user_id", userID, "daemon_id", daemonID, "request_id", request.RequestID)
			return lostToolRequest(interrupted, request.RequestID), dispatchInterrupted, nil
		}
	}
}

// nextToolReply waits until deadline for the next reply on inbox. done is false
// when none came; err is set only for a failure other than that.
func (r *NATSDaemonRouter) nextToolReply(ctx context.Context, inbox *replyInbox, deadline time.Time) (resp *ToolExecutionResponse, done bool, err error) {
	msg, err := inbox.next(ctx, deadline)
	if err != nil {
		if errors.Is(err, nats.ErrTimeout) && ctx.Err() == nil {
			return nil, false, nil
		}
		return nil, true, redeliveryWaitError(ctx, err)
	}
	resp, err = decodeToolReply(msg)
	return resp, true, err
}

// awaitDaemonOrReply waits until a gateway holds daemonID's stream again (see
// awaitDaemon) or a reply lands on inbox, whichever is first, up to by.
func (r *NATSDaemonRouter) awaitDaemonOrReply(ctx context.Context, inbox *replyInbox, userID, daemonID string, by time.Time) (msg *nats.Msg, reachable bool, err error) {
	waitCtx, stop := context.WithCancel(ctx)
	defer stop()
	probe := make(chan error, 1)
	go func() {
		err := r.awaitDaemon(waitCtx, userID, daemonID, by, false)
		probe <- err
		stop() // ends the inbox wait below
	}()
	msg, err = inbox.next(waitCtx, by)
	if err == nil {
		return msg, false, nil
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	// by passing reads as nats.ErrTimeout, or as the bare DeadlineExceeded
	// when the probe's stop lands between the deadline and next's check.
	if !errors.Is(err, nats.ErrTimeout) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return nil, false, err
	}
	return nil, <-probe == nil, nil
}

// statusDeferred reports whether err is a daemon's refusal to answer
// tool.status FOR NOW, rather than an answer about the request: the
// workspace-recovery admission refusal (ErrRecoveryFinalizing), which daemons
// sent for tool.status too while any worktree on the machine finalized a
// recovery, until tool.status was answered ahead of admission. The request is
// neither known nor lost; asking again after a pause gets the real answer.
// Read as "the daemon cannot say", it turned a deploy that was still running
// into a lost request (prod 2026-11-30, rc-train v1.40.0-rc.3), and a reclaim
// sweep into a batch of them on every machine it ran on.
func statusDeferred(err error) bool {
	return IsRecoveryFinalizing(err)
}

// toolRequestState asks daemonID what became of requestID. A daemon that
// answered with a failure (it does not know the command) is reported as
// errDaemonReportedFailure; anything else is the transport's error.
func (r *NATSDaemonRouter) toolRequestState(ctx context.Context, userID, daemonID, requestID string) (ToolRequestState, error) {
	status, err := r.toolRequestStatus(ctx, userID, daemonID, requestID)
	return status.State, err
}

// toolRequestStatus is toolRequestState with the daemon's whole answer.
func (r *NATSDaemonRouter) toolRequestStatus(ctx context.Context, userID, daemonID, requestID string) (ToolStatusResponse, error) {
	payload, err := json.Marshal(ToolStatusRequest{RequestID: requestID})
	if err != nil {
		return ToolStatusResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, toolStatusTimeout)
	defer cancel()
	data, cmdID, err := r.buildDaemonCommand(ctx, ToolStatusCommand, payload, int32(toolStatusTimeout.Milliseconds()))
	if err != nil {
		return ToolStatusResponse{}, err
	}
	reply, err := r.sendDaemonCommandData(ctx, userID, daemonID, ToolStatusCommand, data, cmdID, int32(toolStatusTimeout.Milliseconds()))
	if err != nil {
		return ToolStatusResponse{}, err
	}
	var status ToolStatusResponse
	if err := json.Unmarshal(reply, &status); err != nil {
		return ToolStatusResponse{}, fmt.Errorf("%w: unreadable %s answer: %v", errDaemonReportedFailure, ToolStatusCommand, err)
	}
	return status, nil
}

// Reattaching to a tool request from another process.
//
// awaitRedelivery covers a STREAM that drops under a call: the worker that
// sent it is still waiting. A worker that goes away itself — every
// reliant-temporal-worker rollout releases its in-flight activities — leaves
// nobody waiting, and Temporal retries the activity on another worker. For a
// run step that retry used to be refused outright (the command may have run),
// pausing the run on every deploy. The daemon still has the command, though:
// running, or finished with its result held. A caller that sent the request
// under an id it can derive again (ToolRequest.RequestID) reattaches to it
// here: subscribe to its result subject, ask the daemon what became of it, and
// wait for the result while the daemon vouches for it. Nothing is ever sent
// to run.

var _ ToolRequestReattacher = (*NATSDaemonRouter)(nil)

// ReattachToolRequest implements ToolRequestReattacher. The daemon is the
// one selector resolves to now, which is the one the request went to for a
// selector naming a machine by id (a run step's always does once its checkout
// is resolved); another daemon does not know the request, and the call is not
// attached.
func (r *NATSDaemonRouter) ReattachToolRequest(ctx context.Context, userID, requestID string, selector *DaemonSelector) (*ToolExecutionResponse, bool, error) {
	if !resultRequestIDPattern.MatchString(requestID) {
		return nil, false, nil
	}
	daemonID, err := r.resolveDaemonID(ctx, userID, selector)
	if err != nil {
		logging.InfoContext(ctx, "[DaemonRouter] cannot reattach to a tool request: its machine does not resolve",
			"user_id", userID, "request_id", requestID, "error", err)
		return nil, false, fmt.Errorf("%w: its machine does not resolve: %v", ErrReattachUndetermined, err)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Minute) // toolRequestRoundTrip's default
	}
	inbox, err := openReplyInbox(r.nc, toolResultSubject(userID, daemonID, requestID))
	if err != nil {
		logging.WarnContext(ctx, "[DaemonRouter] cannot reattach to a tool request: no result subscription",
			"user_id", userID, "daemon_id", daemonID, "request_id", requestID, "error", err)
		return nil, false, fmt.Errorf("%w: no result subscription: %v", ErrReattachUndetermined, err)
	}
	defer inbox.close()

	status, early, err := r.reattachStatus(ctx, inbox, userID, daemonID, requestID, earliest(deadline, time.Now().Add(inFlightReconnectGrace)), deadline)
	if early != nil {
		return early, true, nil
	}
	if err != nil {
		// A daemon older than tool.status answers it with a failure: it keeps
		// no results, so nothing of the request is waiting there. One that
		// could not be reached, or kept deferring its answer, cannot vouch for
		// the request either — but it may still be running it, and the caller
		// is told so (ErrReattachUndetermined).
		logging.InfoContext(ctx, "[DaemonRouter] cannot reattach to a tool request: the daemon cannot say what became of it",
			"user_id", userID, "daemon_id", daemonID, "request_id", requestID, "error", err)
		if errors.Is(err, errDaemonReportedFailure) && !statusDeferred(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: %v", ErrReattachUndetermined, err)
	}
	switch {
	case status.State == ToolRequestRunning, status.State == ToolRequestCompleted:
	case status.State == ToolRequestDelivered && status.Resent:
	default:
		// Unknown: the daemon restarted (or never got it). Delivered and not
		// resent: a gateway took the result for a waiter that is gone, and
		// this daemon keeps no copy. Either way no result is coming.
		logging.InfoContext(ctx, "[DaemonRouter] cannot reattach to a tool request: the daemon holds neither it nor its result",
			"user_id", userID, "daemon_id", daemonID, "request_id", requestID, "state", status.State)
		return nil, false, nil
	}

	logging.InfoContext(ctx, "[DaemonRouter] reattached to a tool request an earlier process sent; waiting for its result",
		"user_id", userID, "daemon_id", daemonID, "request_id", requestID, "state", status.State, "deadline", deadline)
	msg := fmt.Sprintf("%s while waiting for tool request %q, which an earlier attempt sent; the request outcome is unknown",
		ErrDaemonConnectionInterrupted, requestID)
	interrupted := &ToolExecutionResponse{RequestID: requestID, IsError: true, ErrorCode: ErrorCodeDaemonInterrupted,
		Content: msg, ErrorMessage: msg}
	resp, _, err := r.followToolResult(ctx, inbox, userID, daemonID, requestID, interrupted, deadline)
	if err != nil {
		return nil, true, err
	}
	return resp, true, nil
}

// reattachStatus asks daemonID about requestID, riding out a daemon that is
// briefly unreachable until by, and one that defers its answer
// (statusDeferred) until deadline: that daemon is there, and holds the
// request or knows it does not. A result that lands on inbox meanwhile is
// returned as early. err wraps errDaemonReportedFailure when the daemon
// answered and could not say (one too old to know tool.status).
func (r *NATSDaemonRouter) reattachStatus(ctx context.Context, inbox *replyInbox, userID, daemonID, requestID string, by, deadline time.Time) (status ToolStatusResponse, early *ToolExecutionResponse, err error) {
	for {
		status, err = r.toolRequestStatus(ctx, userID, daemonID, requestID)
		if err != nil && statusDeferred(err) && ctx.Err() == nil {
			logging.InfoContext(ctx, "[DaemonRouter] the daemon deferred its answer about a tool request to reattach to; asking again",
				"user_id", userID, "daemon_id", daemonID, "request_id", requestID, "error", err)
			resp, done, nextErr := r.nextToolReply(ctx, inbox, earliest(deadline, time.Now().Add(statusDeferredInterval)))
			if done && nextErr == nil && resp.ErrorCode != ErrorCodeDaemonInterrupted {
				return status, resp, nil
			}
			if (done && nextErr != nil) || ctx.Err() != nil || !time.Now().Before(deadline) {
				return status, nil, err
			}
			// A daemon that answers again starts a fresh reconnect window.
			by = earliest(deadline, time.Now().Add(inFlightReconnectGrace))
			continue
		}
		if err == nil || errors.Is(err, errDaemonReportedFailure) || ctx.Err() != nil {
			return status, nil, err
		}
		msg, reachable, waitErr := r.awaitDaemonOrReply(ctx, inbox, userID, daemonID, by)
		switch {
		case waitErr != nil:
			return status, nil, waitErr
		case msg != nil:
			resp, decodeErr := decodeToolReply(msg)
			if decodeErr == nil && resp.ErrorCode != ErrorCodeDaemonInterrupted {
				return status, resp, nil
			}
		case !reachable:
			return status, nil, err
		}
		// Reachable, and the question still failed: pause before asking
		// again, taking a result that lands meanwhile.
		resp, done, nextErr := r.nextToolReply(ctx, inbox, earliest(by, time.Now().Add(reconnectProbeInterval)))
		if done && nextErr == nil && resp.ErrorCode != ErrorCodeDaemonInterrupted {
			return status, resp, nil
		}
		if !time.Now().Before(by) {
			return status, nil, err
		}
	}
}

// decodeToolReply reads one tools.request.sync reply.
func decodeToolReply(msg *nats.Msg) (*ToolExecutionResponse, error) {
	var resp ToolExecutionResponse
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return nil, fmt.Errorf("unmarshal tool response: %w", err)
	}
	return &resp, nil
}

// redeliveryWaitError names a redelivery wait that ended for the caller's
// reasons the way a round trip that did would be named.
func redeliveryWaitError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("tool request via NATS failed: %w", ctxErr)
	}
	return daemonRequestError("tool request", err)
}

// lostToolRequest reports an interrupted request whose daemon came back
// without it.
func lostToolRequest(interrupted *ToolExecutionResponse, requestID string) *ToolExecutionResponse {
	return withMessage(interrupted, fmt.Sprintf(
		"%s while waiting for tool request %q response, and the machine no longer knows the request: "+
			"its daemon restarted (or never received the request), so the outcome is unknown; "+
			"verify its effects before re-running it",
		ErrDaemonConnectionInterrupted, requestID))
}

// withMessage is resp saying message. A transport failure carries no Content
// of its own; the executor shows the model its ErrorMessage instead.
func withMessage(resp *ToolExecutionResponse, message string) *ToolExecutionResponse {
	out := *resp
	out.ErrorMessage = message
	return &out
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
