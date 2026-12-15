// forge:deps — consumer-declared interfaces for this package's Deps.
package webhookout

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

// Endpoints stores webhook endpoints. store.WebhookEndpointExtStore satisfies
// it.
type Endpoints interface {
	InsertWebhookEndpoint(ctx context.Context, e *core.WebhookEndpoint, s *core.WebhookEndpointSecret) error
	LoadWebhookEndpoint(ctx context.Context, id string) (*core.WebhookEndpoint, error)
	ListWebhookEndpointsForOrg(ctx context.Context, orgID string, enabledOnly bool) ([]*core.WebhookEndpoint, error)
	SaveWebhookEndpoint(ctx context.Context, e *core.WebhookEndpoint) error
	RemoveWebhookEndpoint(ctx context.Context, id string) error
}

// Secrets rotates an endpoint's signing secret.
// store.WebhookEndpointSecretExtStore satisfies it.
type Secrets interface {
	RotateWebhookEndpointSecret(ctx context.Context, s *core.WebhookEndpointSecret, overlapUntil, now time.Time) error
}

// Deliveries reads the delivery log and reopens a delivery for redelivery,
// undoing the reopen when its workflow cannot start.
// store.WebhookDeliveryExtStore satisfies it.
type Deliveries interface {
	LoadWebhookDelivery(ctx context.Context, id string) (*core.WebhookDelivery, error)
	ListWebhookDeliveriesForEndpoint(ctx context.Context, endpointID string, status core.WebhookDeliveryStatus, beforeCreated time.Time, beforeID string, limit int) ([]*core.WebhookDelivery, error)
	ReopenWebhookDelivery(ctx context.Context, id string) error
	UnreopenWebhookDelivery(ctx context.Context, id string, status core.WebhookDeliveryStatus, completedAt *time.Time) error
}

// Attempts reads deliveries' attempts. store.WebhookDeliveryAttemptExtStore
// satisfies it.
type Attempts interface {
	ListWebhookDeliveryAttempts(ctx context.Context, deliveryIDs []string, perDelivery int) ([]core.WebhookDeliveryAttempt, error)
}

// Sealer seals a signing secret under the org's vault key. vault.Service
// satisfies it.
type Sealer interface {
	Seal(ctx context.Context, tenant vault.Tenant, plaintext, aad []byte) ([]byte, error)
}

// Starter starts a delivery's workflow (delivery.Starter): redeliver false
// is the first start, true a manual redelivery of a closed one.
type Starter interface {
	StartDelivery(ctx context.Context, deliveryID string, redeliver bool) error
}

// URLChecker refuses a destination the deployment may not reach.
// netguard.Policy satisfies it.
type URLChecker interface {
	CheckURL(ctx context.Context, rawURL string) error
}

// Principals tells whether the request acts as a service account: an Engine
// app key, which manages its org's endpoints without being an org admin.
type Principals interface {
	IsServiceAccount(ctx context.Context) bool
}
