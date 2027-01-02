// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// EventStores is the generated stores behind the event, registration and
// root-status reads of this package. They are forwarded one by one rather than
// embedded: the stores also carry GetTriggerEventByDedupe, which the embedded
// rowreads.Reads serves for other areas too, and two embedded copies would
// make that selector ambiguous.
type EventStores struct {
	events        store.TriggerEventExtStore
	registrations store.TriggerRegistrationExtStore
	workflows     store.WorkflowExtStore
}

func (s EventStores) ListStalePendingTriggerEvents(ctx context.Context, olderThan time.Time, limit int) ([]*core.TriggerEvent, error) {
	return s.events.ListStalePendingTriggerEvents(ctx, olderThan, limit)
}

func (s EventStores) SettlePendingTriggerEvent(ctx context.Context, id string, outcome core.TriggerEventOutcome, detail string, def *core.TriggerEventDefinition) (bool, error) {
	return s.events.SettlePendingTriggerEvent(ctx, id, outcome, detail, def)
}

func (s EventStores) GetLatestTriggerEvent(ctx context.Context, triggerID string, outcome *core.TriggerEventOutcome) (*core.TriggerEvent, error) {
	return s.events.GetLatestTriggerEvent(ctx, triggerID, outcome)
}

func (s EventStores) GetTriggerRegistration(ctx context.Context, triggerID string) (*core.TriggerRegistration, error) {
	return s.registrations.GetTriggerRegistration(ctx, triggerID)
}

func (s EventStores) UpsertTriggerRegistration(ctx context.Context, reg *core.TriggerRegistration) error {
	return s.registrations.UpsertTriggerRegistration(ctx, reg)
}

func (s EventStores) AlertConnectionClock(ctx context.Context) (time.Time, error) {
	return s.registrations.AlertConnectionClock(ctx)
}

func (s EventStores) RecordAlertConnection(ctx context.Context, triggerID string, started time.Time, failure string) (core.AlertConnectionWrite, error) {
	return s.registrations.RecordAlertConnection(ctx, triggerID, started, failure)
}

func (s EventStores) ForgetAlertConnections(ctx context.Context) error {
	return s.registrations.ForgetAlertConnections(ctx)
}

func (s EventStores) ListFailedAlertConnections(ctx context.Context) ([]string, error) {
	return s.registrations.ListFailedAlertConnections(ctx)
}

func (s EventStores) RootWorkflowStatusForChats(ctx context.Context, chatIDs []string) (map[string]core.WorkflowStatus, error) {
	return s.workflows.RootWorkflowStatusForChats(ctx, chatIDs)
}

// ReceiptStores is the generated delivery inbox behind Intake's
// ReceiptStore: a receipt's linked event, and the transaction that records
// an event with its receipt link.
type ReceiptStores struct {
	deliveries store.TriggerDeliveryExtStore
}

func (s ReceiptStores) TriggerDeliveryEvent(ctx context.Context, id, triggerID, userID string) (*core.TriggerEvent, error) {
	return s.deliveries.LoadDeliveryTriggerEvent(ctx, id, triggerID, userID)
}

func (s ReceiptStores) RecordDeliveryTriggerEvent(ctx context.Context, id, token string, event *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	return s.deliveries.RecordDeliveryTriggerEvent(ctx, id, token, event, adm)
}

// AdmissionStores is the generated event store behind Intake's
// AdmissionStore: an arrived event's insert under its declaration's dedupe
// window and rate limit.
type AdmissionStores struct {
	events store.TriggerEventExtStore
}

func (s AdmissionStores) AdmitTriggerEvent(ctx context.Context, ev *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	return s.events.AdmitTriggerEvent(ctx, ev, adm)
}

// TriggerStores is the generated trigger store behind the whole-table reads
// and the lock and projection writes of the syncer, reconciler and alerting.
// Forwarded one by one for the same reason as EventStores.
type TriggerStores struct {
	triggers    store.TriggerExtStore
	connections store.ConnectionExtStore
	appLinks    store.ProjectHostedAppLinkExtStore
}

func (s TriggerStores) ListProjectHostedAppLinks(ctx context.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error) {
	return s.appLinks.ListProjectHostedAppLinks(ctx, projectIDs)
}

// OrgAppProject is the project of the org that holds the app, "" for none.
func (s TriggerStores) OrgAppProject(ctx context.Context, orgID, appName string) (string, error) {
	return s.appLinks.OrgAppProject(ctx, orgID, appName)
}

func (s TriggerStores) UpgradeTriggerActivation(ctx context.Context, id, from string, up core.TriggerUpgrade) (bool, error) {
	return s.triggers.UpgradeTriggerActivation(ctx, id, from, up)
}

func (s TriggerStores) ListUserConnections(ctx context.Context, userID, integrationID string) ([]*core.Connection, error) {
	return s.connections.ListUserConnections(ctx, userID, integrationID)
}

func (s TriggerStores) SetTriggerWebhookTokenHash(ctx context.Context, id string, hash []byte) error {
	return s.triggers.SetTriggerWebhookTokenHash(ctx, id, hash)
}

func (s TriggerStores) StageTriggerWebhookPendingToken(ctx context.Context, id string, hash, sealed []byte, keepPrevious bool) (bool, error) {
	return s.triggers.StageTriggerWebhookPendingToken(ctx, id, hash, sealed, keepPrevious)
}

func (s TriggerStores) PromoteTriggerWebhookPendingToken(ctx context.Context, id string, hash []byte) error {
	return s.triggers.PromoteTriggerWebhookPendingToken(ctx, id, hash)
}

func (s TriggerStores) GetTriggerWebhookCredentials(ctx context.Context, id string) (*core.TriggerWebhookCredentials, error) {
	return s.triggers.GetTriggerWebhookCredentials(ctx, id)
}

func (s TriggerStores) GetTrigger(ctx context.Context, id string) (*core.Trigger, error) {
	return s.triggers.GetTrigger(ctx, id)
}

func (s TriggerStores) ListAllTriggers(ctx context.Context) ([]*core.Trigger, error) {
	return s.triggers.ListAllTriggers(ctx)
}

func (s TriggerStores) ListAllWorkflowTriggerActivations(ctx context.Context) ([]*core.Trigger, error) {
	return s.triggers.ListAllWorkflowTriggerActivations(ctx)
}

func (s TriggerStores) LockTrigger(ctx context.Context, id string) error {
	return s.triggers.LockTrigger(ctx, id)
}

func (s TriggerStores) SetTriggerProjection(ctx context.Context, id string, p core.TriggerProjection) error {
	return s.triggers.SetTriggerProjection(ctx, id, p)
}

// Stores is the production store of the trigger package: the database handle
// its transactions open on, joined with the generated stores this package
// owns and the row reads other areas share.
type Stores struct {
	orm.Context
	CapacityStores
	EventStores
	ReceiptStores
	AdmissionStores
	TriggerStores
	rowreads.Reads
	rowreads.Workflows
	// inbox is told of the writes that move an automation in its owner's
	// Inbox (stores_inbox.go).
	inbox chatupdates.UserRefetcher
}

// NewStores joins the test database's handle with the generated trigger stores,
// the workflow writes publishing through the test database's publisher (db.TestDB.Pub):
// the tests' form. Production passes the app's publisher (NewStoresPublishing).
func NewStores(repo *db.TestDB) Stores {
	if repo == nil {
		panic("triggers: NewStores requires a repository")
	}
	return NewStoresPublishing(repo, repo.UpdatePublisher())
}

// NewStoresPublishing joins the database handle with the generated trigger
// stores, the workflow writes publishing what they commit through pub.
func NewStoresPublishing(repo orm.Context, pub core.UpdatePublisher) Stores {
	if repo == nil {
		panic("triggers: NewStoresPublishing requires a database")
	}
	return Stores{
		Context:        repo,
		CapacityStores: NewCapacityStores(repo),
		EventStores: EventStores{
			events:        store.NewTriggerEventExtStore(repo),
			registrations: store.NewTriggerRegistrationExtStore(repo),
			workflows:     store.NewWorkflowExtStore(repo),
		},
		ReceiptStores:   ReceiptStores{deliveries: store.NewTriggerDeliveryExtStore(repo)},
		AdmissionStores: AdmissionStores{events: store.NewTriggerEventExtStore(repo)},
		TriggerStores: TriggerStores{triggers: store.NewTriggerExtStore(repo), connections: store.NewConnectionExtStore(repo),
			appLinks: store.NewProjectHostedAppLinkExtStore(repo)},
		Reads:     rowreads.New(repo),
		Workflows: rowreads.WorkflowsPublishing(repo, pub),
		inbox:     chatupdates.NewFromORM(repo, repo, pub),
	}
}

var (
	_ FireRepo        = Stores{}
	_ EventFireRepo   = Stores{}
	_ IntakeRepo      = Stores{}
	_ PollRepo        = Stores{}
	_ Repo            = Stores{}
	_ ProjectionStore = Stores{}
	_ AlertingStore   = Stores{}
	_ UpgradeStore    = Stores{}
	_ ReceiptStore    = ReceiptStores{}
	_ AdmissionStore  = AdmissionStores{}
)
