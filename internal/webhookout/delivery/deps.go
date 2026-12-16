// Copyright (c) 2025 Reliant Labs
package delivery

import (
	"context"
	"net/http"
	"time"

	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

// The narrow reads and writes this package makes. Each is satisfied by the
// store's generated ext store of the same entity (store.NewWebhookEndpointExtStore
// and its siblings), bound to the application pool.

// Endpoints reads webhook endpoints and keeps their failure streak.
type Endpoints interface {
	LoadWebhookEndpoint(ctx context.Context, id string) (*core.WebhookEndpoint, error)
	ListWebhookEndpointsForOrg(ctx context.Context, orgID string, enabledOnly bool) ([]*core.WebhookEndpoint, error)
	MarkWebhookEndpointAttempt(ctx context.Context, id string, succeeded bool, at time.Time) error
	DisableFailingWebhookEndpoint(ctx context.Context, id string, since, at time.Time) (*core.WebhookEndpoint, error)
}

// Secrets lists an endpoint's signing secrets that are active now.
type Secrets interface {
	ListActiveWebhookEndpointSecrets(ctx context.Context, endpointID string, now time.Time) ([]core.WebhookEndpointSecret, error)
}

// Deliveries is the delivery log.
type Deliveries interface {
<<<<<<< HEAD
=======
	ListWebhookDispatches(ctx context.Context, limit int) ([]*core.WebhookDelivery, error)
	AckWebhookDispatch(ctx context.Context, id string, generation int64) error
	FailWebhookDeliveryGeneration(ctx context.Context, id string, generation int64, reason string, at time.Time) error
>>>>>>> refs/remotes/origin/main
	EnsureWebhookDelivery(ctx context.Context, d *core.WebhookDelivery) (bool, error)
	LoadWebhookDelivery(ctx context.Context, id string) (*core.WebhookDelivery, error)
	RecordWebhookDeliveryAttempt(ctx context.Context, a core.WebhookDeliveryAttempt) (int, error)
	FailWebhookDelivery(ctx context.Context, id, reason string, at time.Time) error
}

// Events reads one run event by its seq.
type Events interface {
	LoadRunLogEvent(ctx context.Context, runID string, seq int64) (*core.RunLogEvent, error)
}

// Outbox is the fan-out queue the run event projection fills.
type Outbox interface {
	ClaimWebhookOutbox(ctx context.Context, now, leaseUntil time.Time, max int) ([]core.WebhookOutboxRow, error)
	DeleteWebhookOutboxRow(ctx context.Context, runID string, seq int64) error
}

// Opener opens a sealed secret. *vault.Service is one.
type Opener interface {
	Open(ctx context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error)
}

// Sender POSTs a delivery and returns the response's status code; an error
// means no response came. sender.Service is one.
type Sender interface {
	Post(ctx context.Context, url string, header http.Header, body []byte) (int, error)
}

// WorkflowStarter starts a delivery workflow. Satisfied by client.Client.
type WorkflowStarter interface {
	ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, workflow any, args ...any) (client.WorkflowRun, error)
}
