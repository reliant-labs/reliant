// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/store"
)

// The writes of Stores that add an automation's item to its owner's Inbox, or
// take it away: a firing recorded failed (it never launched), and a source
// that needs a new sign-in or got one, and an alert connection that has failed
// for a while or works again. Each is the embedded store's write,
// announced once it has committed (chatupdates.AnnounceInbox). LaunchLedger and
// NewPauser do the same for a launch and a system pause.

// What AnnounceInbox logs these as.
const (
	inboxLaunchFailed = "automation launch failed"
	inboxSourceSignIn = "automation source sign-in"
	inboxAlerts       = "automation alert connection"
	inboxPaused       = "automation paused"
	inboxEdited       = "automation edited"
)

// AnnounceLaunchFailed tells ev's owner's clients to read their Inbox when ev
// was recorded failed: a firing that never launched.
func AnnounceLaunchFailed(ctx context.Context, updates chatupdates.UserRefetcher, ev *core.TriggerEvent) {
	if ev != nil && ev.TriggerID != nil && ev.Outcome == core.TriggerEventFailed {
		chatupdates.AnnounceInbox(ctx, updates, ev.UserID, inboxLaunchFailed, ev.ID)
	}
}

func (s Stores) CreateTriggerEvent(ctx context.Context, ev *core.TriggerEvent) (bool, error) {
	created, err := s.Reads.CreateTriggerEvent(ctx, ev)
	if err == nil && created {
		AnnounceLaunchFailed(ctx, s.inbox, ev)
	}
	return created, err
}

func (s Stores) SettlePendingTriggerEvent(ctx context.Context, id string, outcome core.TriggerEventOutcome, detail string, def *core.TriggerEventDefinition) (bool, error) {
	settled, err := s.EventStores.SettlePendingTriggerEvent(ctx, id, outcome, detail, def)
	if err != nil || !settled || outcome != core.TriggerEventFailed {
		return settled, err
	}
	chatupdates.AnnounceInboxOf(ctx, s.inbox, inboxLaunchFailed, id, func(ctx context.Context) (string, error) {
		row, err := store.GetTriggerEventByID(ctx, s.Context, id)
		if err != nil || row.TriggerID == nil {
			return "", err
		}
		return row.UserID, nil
	})
	return true, nil
}

// ExpirePendingTriggerCapacityEvents announces once per owner, however many of
// their events expired.
func (s Stores) ExpirePendingTriggerCapacityEvents(ctx context.Context, recordedBefore time.Time, detail string, limit int) ([]*core.TriggerEvent, error) {
	expired, err := s.CapacityStores.ExpirePendingTriggerCapacityEvents(ctx, recordedBefore, detail, limit)
	if err != nil {
		return expired, err
	}
	ctx, done := chatupdates.WithInboxPassBudget(ctx)
	defer done()
	told := map[string]bool{}
	for _, ev := range expired {
		if ev.TriggerID != nil && !told[ev.UserID] {
			told[ev.UserID] = true
			AnnounceLaunchFailed(ctx, s.inbox, ev)
		}
	}
	return expired, nil
}

func (s Stores) AdmitTriggerEvent(ctx context.Context, ev *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	stored, created, err := s.AdmissionStores.AdmitTriggerEvent(ctx, ev, adm)
	if err == nil && created {
		AnnounceLaunchFailed(ctx, s.inbox, stored)
	}
	return stored, created, err
}

func (s Stores) RecordDeliveryTriggerEvent(ctx context.Context, id, token string, event *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	stored, created, err := s.ReceiptStores.RecordDeliveryTriggerEvent(ctx, id, token, event, adm)
	if err == nil && created {
		AnnounceLaunchFailed(ctx, s.inbox, stored)
	}
	return stored, created, err
}

// UpsertTriggerRegistration announces a source entering or leaving
// needs_reauth. A poll that finds it as it was announces nothing, and a status
// that cannot be read first is taken as moved.
func (s Stores) UpsertTriggerRegistration(ctx context.Context, reg *core.TriggerRegistration) error {
	needed := false
	unknown := false
	if reg != nil {
		before, err := s.GetTriggerRegistration(ctx, reg.TriggerID)
		switch {
		case err == nil:
			needed = before.Status == core.TriggerRegistrationNeedsReauth
		case !errors.Is(err, core.ErrTriggerRegistrationNotFound):
			unknown = true
		}
	}
	if err := s.EventStores.UpsertTriggerRegistration(ctx, reg); err != nil {
		return err
	}
	if !unknown && needed == (reg.Status == core.TriggerRegistrationNeedsReauth) {
		return nil
	}
	chatupdates.AnnounceInboxOf(ctx, s.inbox, inboxSourceSignIn, reg.TriggerID, triggerOwner(s.Context, reg.TriggerID))
	return nil
}

// RecordAlertConnection announces a write that lists the automation in its
// owner's Inbox, or takes it away.
func (s Stores) RecordAlertConnection(ctx context.Context, triggerID string, started time.Time, failure string) (core.AlertConnectionWrite, error) {
	w, err := s.EventStores.RecordAlertConnection(ctx, triggerID, started, failure)
	if err == nil && alertConnectionMovesInbox(w) {
		chatupdates.AnnounceInboxOf(ctx, s.inbox, inboxAlerts, triggerID, triggerOwner(s.Context, triggerID))
	}
	return w, err
}

// triggerOwner reads whose Inbox trigger id's items are in.
func triggerOwner(db orm.Context, id string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		trigger, err := store.GetTrigger(ctx, db, id)
		if err != nil {
			return "", err
		}
		return trigger.UserID, nil
	}
}

// LaunchLedger is the trigger_events ledger a launch writes, announcing the
// launch that ends an automation's failed ones: its "launch failed" item goes.
type LaunchLedger struct {
	launch.TriggerEventStore
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

// NewLaunchLedger is the ledger over db, publishing through pub.
func NewLaunchLedger(db orm.Context, pub core.UpdatePublisher) LaunchLedger {
	return LaunchLedger{TriggerEventStore: store.NewTriggerEventExtStore(db), db: db, inbox: chatupdates.NewFromORM(db, db, pub)}
}

func (l LaunchLedger) UpdateTriggerEventOutcome(ctx context.Context, id string, outcome core.TriggerEventOutcome, detail string, chatID *string) error {
	if err := l.TriggerEventStore.UpdateTriggerEventOutcome(ctx, id, outcome, detail, chatID); err != nil {
		return err
	}
	if outcome == core.TriggerEventLaunched {
		chatupdates.AnnounceInboxOf(ctx, l.inbox, inboxLaunchFailed, id, func(ctx context.Context) (string, error) {
			return store.LaunchEndsFailures(ctx, l.db, id)
		})
	}
	return nil
}

// announcingPauser is a TriggerPauser that announces each pause: it adds the
// item of a pause for want of an org account, and takes away the trigger's
// failed launches, which only a trigger that is on lists.
type announcingPauser struct {
	TriggerPauser
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

// NewPauser is the system's pause of a trigger over db, publishing through pub.
func NewPauser(db orm.Context, pub core.UpdatePublisher) TriggerPauser {
	return announcingPauser{TriggerPauser: store.NewTriggerWritesExtStore(db), db: db, inbox: chatupdates.NewFromORM(db, db, pub)}
}

func (p announcingPauser) SystemPauseTrigger(ctx context.Context, id, reason string) (bool, error) {
	paused, err := p.TriggerPauser.SystemPauseTrigger(ctx, id, reason)
	if err == nil && paused {
		chatupdates.AnnounceInboxOf(ctx, p.inbox, inboxPaused, id, triggerOwner(p.db, id))
	}
	return paused, err
}

// TriggerEdits is what the trigger service writes of a person's triggers: its
// TriggerWrites, which this package cannot import. A system pause is not one
// of them (NewPauser). store.TriggerWritesExtStore satisfies it.
type TriggerEdits interface {
	CreateTriggerInOrg(ctx context.Context, t *core.Trigger, reads ...store.OrgRead) error
	UpdateTriggerInOrg(ctx context.Context, t *core.Trigger, reads ...store.OrgRead) error
	EnableTrigger(ctx context.Context, id string, enabled bool) error
	TriggerChanges(ctx context.Context, userID, triggerID string) ([]core.TriggerChange, error)
	LockActivationDependencies(ctx context.Context, user, project string) error
}

// OwnerWrites is a person's writes of their triggers, announced: only a
// trigger that is on lists its failures, and an edit can turn one on or off,
// rename it or move it to another project. A new trigger has no item yet.
type OwnerWrites struct {
	TriggerEdits
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

// NewOwnerWrites is the writes over db, publishing through pub.
func NewOwnerWrites(db orm.Context, pub core.UpdatePublisher) OwnerWrites {
	return OwnerWrites{TriggerEdits: store.NewTriggerWritesExtStore(db), db: db, inbox: chatupdates.NewFromORM(db, db, pub)}
}

func (w OwnerWrites) EnableTrigger(ctx context.Context, id string, enabled bool) error {
	if err := w.TriggerEdits.EnableTrigger(ctx, id, enabled); err != nil {
		return err
	}
	chatupdates.AnnounceInboxOf(ctx, w.inbox, inboxEdited, id, triggerOwner(w.db, id))
	return nil
}

func (w OwnerWrites) UpdateTriggerInOrg(ctx context.Context, t *core.Trigger, reads ...store.OrgRead) error {
	if err := w.TriggerEdits.UpdateTriggerInOrg(ctx, t, reads...); err != nil {
		return err
	}
	chatupdates.AnnounceInbox(ctx, w.inbox, t.UserID, inboxEdited, t.ID)
	return nil
}

// OwnerTriggers is the trigger rows, a removal announced: it takes the
// trigger's items with it.
type OwnerTriggers struct {
	store.TriggerExtStore
	inbox chatupdates.UserRefetcher
}

// NewOwnerTriggers is the rows over db, publishing through pub.
func NewOwnerTriggers(db orm.Context, pub core.UpdatePublisher) OwnerTriggers {
	return OwnerTriggers{TriggerExtStore: store.NewTriggerExtStore(db), inbox: chatupdates.NewFromORM(db, db, pub)}
}

func (r OwnerTriggers) RemoveTrigger(ctx context.Context, id string) error {
	// Read first: the row names its owner only while it exists.
	trigger, readErr := r.GetTrigger(ctx, id)
	if err := r.TriggerExtStore.RemoveTrigger(ctx, id); err != nil {
		return err
	}
	if errors.Is(readErr, core.ErrTriggerNotFound) {
		return nil
	}
	chatupdates.AnnounceInboxOf(ctx, r.inbox, inboxEdited, id, func(context.Context) (string, error) {
		if readErr != nil {
			return "", readErr
		}
		return trigger.UserID, nil
	})
	return nil
}
