// Copyright (c) 2025 Reliant Labs

// Package delivery delivers Reliant Engine's webhooks out: the relay that fans
// each run event out of webhook_outbox to its org's endpoints, and the Temporal
// workflow that delivers one event to one endpoint, at least once, with
// exponential retry for RetryWindow (3 days), recording every attempt.
// dev-docs/design/webhooks-out.md has the design.
//
//forge:exclude-contract: Temporal workflow/activity receivers and a relay loop the worker wires; the API's management service (internal/webhookout) declares the narrow starter it needs
package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Names registered with Temporal.
const (
	WorkflowName         = "WebhookDeliveryWorkflow"
	AttemptActivityName  = "WebhookDeliveryAttempt"
	SettleActivityName   = "WebhookDeliverySettle"
	attemptFailedErrType = "WebhookAttemptFailed"
)

// The retry schedule: every attempt that does not get a 2xx is retried, after
// InitialRetryInterval doubling up to MaxRetryInterval, until RetryWindow has
// passed since the first attempt. About 80 attempts over 3 days.
var (
	RetryWindow          = 72 * time.Hour
	InitialRetryInterval = 10 * time.Second
	MaxRetryInterval     = time.Hour
	// AttemptTimeout bounds one attempt: the request (sender.RequestTimeout) and the
	// delivery log's writes.
	AttemptTimeout = time.Minute
)

// DeliveryInput names the delivery a workflow runs. The rest (endpoint, event)
// is read by each attempt, so an endpoint's new URL or secret applies to the
// next attempt of a delivery already in flight.
type DeliveryInput struct {
	DeliveryID string `json:"delivery_id"`
<<<<<<< HEAD
=======
	Generation int64  `json:"generation,omitempty"`
>>>>>>> refs/remotes/origin/main
}

// AttemptOutput is how a delivery ended, for the Temporal UI.
type AttemptOutput struct {
	Status     core.WebhookDeliveryStatus `json:"status"`
	StatusCode int                        `json:"status_code,omitempty"`
	Attempt    int                        `json:"attempt,omitempty"`
	Note       string                     `json:"note,omitempty"`
}

// SettleInput is the settle activity's input: a delivery whose retries ran out.
type SettleInput struct {
	DeliveryID string `json:"delivery_id"`
<<<<<<< HEAD
=======
	Generation int64  `json:"generation,omitempty"`
>>>>>>> refs/remotes/origin/main
	Reason     string `json:"reason"`
}

// DeliveryWorkflow delivers one run event to one endpoint. Its id is the
// delivery's (core.WebhookDeliveryID), so the fan-out never starts two for one
// (endpoint, event). All the work is in the activities: Attempt, retried by
// Temporal on the schedule above, and Settle once the window has passed.
func DeliveryWorkflow(ctx workflow.Context, in DeliveryInput) (*AttemptOutput, error) {
	attemptCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout:    AttemptTimeout,
		ScheduleToCloseTimeout: RetryWindow,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    InitialRetryInterval,
			BackoffCoefficient: 2.0,
			MaximumInterval:    MaxRetryInterval,
		},
	})
	var out AttemptOutput
	err := workflow.ExecuteActivity(attemptCtx, AttemptActivityName, in).Get(ctx, &out)
	if err == nil {
		return &out, nil
	}
	reason := "retries exhausted: " + lastFailure(err)
	settleCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    20,
		},
	})
<<<<<<< HEAD
	if err := workflow.ExecuteActivity(settleCtx, SettleActivityName, SettleInput{DeliveryID: in.DeliveryID, Reason: reason}).Get(ctx, nil); err != nil {
=======
	if err := workflow.ExecuteActivity(settleCtx, SettleActivityName, SettleInput{DeliveryID: in.DeliveryID, Generation: in.Generation, Reason: reason}).Get(ctx, nil); err != nil {
>>>>>>> refs/remotes/origin/main
		return nil, err
	}
	return &AttemptOutput{Status: core.WebhookDeliveryFailed, Note: reason}, nil
}

// lastFailure is the last attempt's failure message, the innermost
// application error when Temporal wrapped it in a timeout.
func lastFailure(err error) string {
	msg := err.Error()
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		msg = app.Error()
	}
	if len(msg) > 500 {
		msg = msg[:500]
	}
	return msg
}

// ErrDeliveryInFlight is a redelivery of a delivery whose workflow is still
// running.
var ErrDeliveryInFlight = errors.New("webhook delivery is still in flight")

// Start starts delivery deliveryID's workflow on taskQueue.
//
// A fan-out start (redeliver false) refuses an id that ever ran
// (REJECT_DUPLICATE), and that refusal is success: the relay that crashed
// between a start and its outbox delete attaches to the delivery it already
// started instead of sending a second. A redelivery (true) reruns a closed
// delivery under the same id (ALLOW_DUPLICATE), so its webhook-id is
// unchanged and a receiver's dedupe still holds; one still running is
// ErrDeliveryInFlight.
func Start(ctx context.Context, starter WorkflowStarter, taskQueue, deliveryID string, redeliver bool) error {
	policy := enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE
	if redeliver {
		policy = enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE
	}
	_, err := starter.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                       deliveryID,
		TaskQueue:                taskQueue,
		WorkflowIDReusePolicy:    policy,
		WorkflowExecutionTimeout: RetryWindow + time.Hour,
	}, WorkflowName, DeliveryInput{DeliveryID: deliveryID})
	var already *serviceerror.WorkflowExecutionAlreadyStarted
	switch {
	case err == nil:
		return nil
	case errors.As(err, &already) && !redeliver:
		return nil
	case errors.As(err, &already):
		return ErrDeliveryInFlight
	default:
		return fmt.Errorf("start webhook delivery %s: %w", deliveryID, err)
	}
}

// MessageID is the webhook-id a delivery is sent with: derived from its id, so
// every attempt and every redelivery of one delivery carries the same one (a
// receiver dedupes on it), and free of the '.' the spec forbids (a run id is
// not ours to constrain).
func MessageID(deliveryID string) string {
	sum := sha256.Sum256([]byte(deliveryID))
	return "msg_" + hex.EncodeToString(sum[:16])
}

// SecretAAD binds a sealed signing secret to its endpoint and row, so a
// ciphertext copied to another endpoint does not open.
func SecretAAD(endpointID, secretID string) []byte {
	return []byte("webhook_endpoint_secret:" + endpointID + ":" + secretID)
}

// Envelope is the body of every delivery, the Standard Webhooks payload
// structure: the event type, when it happened, and its data.
type Envelope struct {
	// Type is the run event type (core.RunLogEventTypes): "run.completed".
	Type string `json:"type"`
	// Timestamp is when the event occurred (not when it was delivered),
	// RFC 3339 with nanoseconds, UTC.
	Timestamp string    `json:"timestamp"`
	Data      EventData `json:"data"`
}

// EventData identifies the event in its run's log and carries its payload.
type EventData struct {
	RunID string `json:"run_id"`
	// Seq is the event's position in its run's log; StreamRunEvents resumes
	// after it.
	Seq          int64 `json:"seq"`
	EventVersion int   `json:"event_version"`
	// WorkflowID is the (sub)workflow that wrote the event: the run, or a
	// child of it.
	WorkflowID string `json:"workflow_id"`
	// Payload is the event's payload (dev-docs/design/run-event-log.md): ids
	// and statuses, never message content, tool arguments or credentials.
	Payload json.RawMessage `json:"payload"`
}

// Body is ev's delivery body. It is a pure function of the event, so every
// attempt sends the same bytes.
func Body(ev *core.RunLogEvent) ([]byte, error) {
	payload := ev.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	return json.Marshal(Envelope{
		Type:      string(ev.Type),
		Timestamp: ev.OccurredAt.UTC().Format(time.RFC3339Nano),
		Data: EventData{
			RunID: ev.RunID, Seq: ev.Seq, EventVersion: ev.Version, WorkflowID: ev.WorkflowID,
			Payload: payload,
		},
	})
}

<<<<<<< HEAD
=======
// StartGeneration dispatches an intent using a stable, non-reusable workflow id.
// A lost response or a crash before acknowledgement can safely retry it.
func StartGeneration(ctx context.Context, starter WorkflowStarter, queue, id string, generation int64) error {
	_, err := starter.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: fmt.Sprintf("%s/redelivery/%d", id, generation), TaskQueue: queue,
		WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionTimeout: RetryWindow + time.Hour,
	}, WorkflowName, DeliveryInput{DeliveryID: id, Generation: generation})
	var already *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &already) {
		return nil
	}
	return err
}

>>>>>>> refs/remotes/origin/main
// Starter starts deliveries on one task queue: the management service's
// seam for a redelivery (webhookout.Starter).
type Starter struct {
	Client    WorkflowStarter
	TaskQueue string
}

// StartDelivery is Start on s's client and task queue.
func (s Starter) StartDelivery(ctx context.Context, deliveryID string, redeliver bool) error {
	return Start(ctx, s.Client, s.TaskQueue, deliveryID, redeliver)
}
