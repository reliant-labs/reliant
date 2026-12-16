// Copyright (c) 2025 Reliant Labs
package core

import (
	"errors"
	"strconv"
	"time"
)

// Reliant Engine's webhooks out (dev-docs/design/webhooks-out.md): an org's
// endpoints receive its runs' events (run_event_log), signed per the Standard
// Webhooks spec. internal/webhookout is the service; these are its rows.

// WebhookEndpoint is one org's registered URL.
type WebhookEndpoint struct {
	ID          string
	OrgID       string
	CreatedBy   string
	URL         string
	Description string
	// EventTypes is the filter: the run event types delivered. Empty is
	// every type.
	EventTypes []RunLogEventType
	Enabled    bool
	// DisabledReason is WebhookDisabledByUser or WebhookDisabledFailing while
	// the endpoint is disabled, "" while it is enabled.
	DisabledReason string
	DisabledAt     *time.Time
	// FailingSince is the first failed attempt since the last successful
	// one; nil while the last attempt succeeded, or before any.
	FailingSince *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Admits reports whether the endpoint's filter admits events of type t.
func (e *WebhookEndpoint) Admits(t RunLogEventType) bool {
	if len(e.EventTypes) == 0 {
		return true
	}
	for _, want := range e.EventTypes {
		if want == t {
			return true
		}
	}
	return false
}

// Why a webhook endpoint is disabled (webhook_endpoints.disabled_reason).
const (
	WebhookDisabledByUser  = "user"
	WebhookDisabledFailing = "failing"
)

// WebhookEndpointSecret is one sealed signing secret of an endpoint. A secret
// with no ExpiresAt is the current one; a rotation gives the previous one an
// ExpiresAt at the end of its overlap window.
type WebhookEndpointSecret struct {
	ID           string
	EndpointID   string
	OrgID        string
	SecretSealed []byte
	CreatedAt    time.Time
	ExpiresAt    *time.Time
}

// WebhookDeliveryStatus is a delivery's state (webhook_deliveries.status).
type WebhookDeliveryStatus string

const (
	// WebhookDeliveryPending: started and not yet settled.
	WebhookDeliveryPending WebhookDeliveryStatus = "pending"
	// WebhookDeliverySucceeded: an attempt got a 2xx.
	WebhookDeliverySucceeded WebhookDeliveryStatus = "succeeded"
	// WebhookDeliveryFailed: the retry window ran out, the endpoint was
	// disabled, or the event no longer exists.
	WebhookDeliveryFailed WebhookDeliveryStatus = "failed"
)

// WebhookDelivery is one run event's delivery to one endpoint, the delivery
// log's row. Its ID is WebhookDeliveryID(endpoint, run, seq), which is also
// its Temporal workflow id.
type WebhookDelivery struct {
<<<<<<< HEAD
	ID             string
	EndpointID     string
	OrgID          string
	RunID          string
	Seq            int64
	EventType      RunLogEventType
	Status         WebhookDeliveryStatus
	Attempts       int
	LastStatusCode *int
	LastError      string
	LastLatencyMs  *int
	LastAttemptAt  *time.Time
	CreatedAt      time.Time
	CompletedAt    *time.Time
=======
	ID                 string
	EndpointID         string
	OrgID              string
	RunID              string
	Seq                int64
	EventType          RunLogEventType
	Status             WebhookDeliveryStatus
	Attempts           int
	LastStatusCode     *int
	LastError          string
	LastLatencyMs      *int
	LastAttemptAt      *time.Time
	CreatedAt          time.Time
	CompletedAt        *time.Time
	DispatchPending    bool
	DispatchGeneration int64
>>>>>>> refs/remotes/origin/main
}

// WebhookDeliveryAttempt is one HTTP attempt of a delivery.
type WebhookDeliveryAttempt struct {
<<<<<<< HEAD
	DeliveryID  string
	Attempt     int
	AttemptedAt time.Time
=======
	DeliveryID         string
	DispatchGeneration int64
	Attempt            int
	AttemptedAt        time.Time
>>>>>>> refs/remotes/origin/main
	// StatusCode is the response's; nil when no response came (a refused or
	// failed connection, a timeout).
	StatusCode *int
	LatencyMs  int
	Error      string
	Succeeded  bool
}

// WebhookOutboxRow is one run event awaiting fan-out to its org's endpoints.
type WebhookOutboxRow struct {
	RunID     string
	Seq       int64
	OrgID     string
	EventType RunLogEventType
	CreatedAt time.Time
}

// WebhookDeliveryID is the delivery id, and Temporal workflow id, of run
// event (runID, seq) to endpointID. It is deterministic, so a fan-out that
// runs twice (a relay that crashed between the start and the outbox delete)
// attaches to the delivery it already started instead of starting a second.
func WebhookDeliveryID(endpointID, runID string, seq int64) string {
	return "whd-" + endpointID + "-" + runID + "-" + strconv.FormatInt(seq, 10)
}

// ErrWebhookEndpointNotFound is a missing webhook endpoint.
var ErrWebhookEndpointNotFound = errors.New("webhook endpoint not found")

// ErrWebhookDeliveryNotFound is a missing webhook delivery.
var ErrWebhookDeliveryNotFound = errors.New("webhook delivery not found")

// ErrRunLogEventNotFound is a run event that is not (or no longer) in its
// run's log.
var ErrRunLogEventNotFound = errors.New("run log event not found")
