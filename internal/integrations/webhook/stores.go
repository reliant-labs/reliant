// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Stores is the production store of both receivers and the delivery relay:
// the generated stores that own the delivery inbox, its receipt transaction,
// the integration routes and the access grants a revocation deletes. The
// generated methods are forwarded one by one, not embedded.
//
// The database handle alone satisfies none of Store, RelayStore or
// ReceiptStore, so a receiver cannot be built without the delivery inbox: it
// does not compile.
type Stores struct {
	deliveries store.TriggerDeliveryExtStore
	triggers   store.TriggerExtStore
	access     store.IntegrationEventAccessExtStore
}

// NewStores builds the generated webhook stores over db.
func NewStores(db orm.Context) Stores {
	if db == nil {
		panic("webhook: NewStores requires a database")
	}
	return Stores{deliveries: store.NewTriggerDeliveryExtStore(db), triggers: store.NewTriggerExtStore(db),
		access: store.NewIntegrationEventAccessExtStore(db)}
}

// RevokeIntegrationAccess deletes the grants a provider revocation names, for
// every user. It returns how many it removed.
func (s Stores) RevokeIntegrationAccess(ctx context.Context, integration string, rev core.IntegrationAccessRevocation) (int64, error) {
	n, err := s.access.RevokeIntegrationAccess(ctx, integration, rev)
	if err != nil {
		return 0, fmt.Errorf("revoke integration access: %w", err)
	}
	return n, nil
}

func (s Stores) RecordTriggerDelivery(ctx context.Context, d core.TriggerDelivery, revocations []core.IntegrationAccessRevocation) (bool, error) {
	return s.deliveries.RecordTriggerDelivery(ctx, d, revocations)
}

func (s Stores) TriggerDeliveryEvent(ctx context.Context, id, triggerID, userID string) (*core.TriggerEvent, error) {
	return s.deliveries.LoadDeliveryTriggerEvent(ctx, id, triggerID, userID)
}

func (s Stores) ClaimTriggerDeliveries(ctx context.Context, now, until time.Time, token string, limit int) ([]core.TriggerDelivery, error) {
	return s.deliveries.ClaimTriggerDeliveries(ctx, now, until, token, limit)
}

func (s Stores) FindTriggerDelivery(ctx context.Context, key core.TriggerDelivery) (*core.TriggerDelivery, error) {
	return s.deliveries.FindTriggerDelivery(ctx, key)
}

func (s Stores) RetryCallerNotifiedTriggerDelivery(ctx context.Context, d core.TriggerDelivery) (*core.TriggerDelivery, error) {
	return s.deliveries.RetryCallerNotifiedTriggerDelivery(ctx, d)
}

func (s Stores) SettleTriggerDelivery(ctx context.Context, id, token string, st core.TriggerDeliverySettlement) (bool, error) {
	return s.deliveries.SettleTriggerDelivery(ctx, id, token, st)
}

func (s Stores) RenewTriggerDelivery(ctx context.Context, id, token string, now, until time.Time) (bool, error) {
	return s.deliveries.RenewTriggerDelivery(ctx, id, token, now, until)
}

func (s Stores) PruneTriggerDeliveries(ctx context.Context, before time.Time) (int64, error) {
	return s.deliveries.PruneTriggerDeliveries(ctx, before)
}

func (s Stores) GetTrigger(ctx context.Context, id string) (*core.Trigger, error) {
	return s.triggers.GetTrigger(ctx, id)
}

func (s Stores) TriggerMovedSince(ctx context.Context, userID, id string, since time.Time) (bool, error) {
	return s.triggers.TriggerMovedSince(ctx, userID, id, since)
}

func (s Stores) GetTriggerWebhookCredentials(ctx context.Context, id string) (*core.TriggerWebhookCredentials, error) {
	return s.triggers.GetTriggerWebhookCredentials(ctx, id)
}

func (s Stores) ListIntegrationTriggers(ctx context.Context, integration string) ([]*core.IntegrationTriggerRoute, error) {
	return s.triggers.ListIntegrationTriggers(ctx, integration)
}

func (s Stores) ListAccessRoutedTriggers(ctx context.Context, integration, account, resource string, freshAfter time.Time) ([]*core.Trigger, error) {
	return s.triggers.ListAccessRoutedTriggers(ctx, integration, account, resource, freshAfter)
}

var (
	_ Store        = Stores{}
	_ RelayStore   = Stores{}
	_ ReceiptStore = Stores{}
)
