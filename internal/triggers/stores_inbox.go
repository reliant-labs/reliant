// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The writes of Stores that add an automation's item to its owner's Inbox, or
// take it away: a firing recorded failed (it never launched), and a source
// that needs a new sign-in or got one. Each is the embedded store's write,
// announced once it has committed (chatupdates.AnnounceInbox). LaunchLedger and
// NewPauser do the same for a launch and a system pause.

// What AnnounceInbox logs these as.
const (
	inboxLaunchFailed = "automation launch failed"
	inboxSourceSignIn = "automation source sign-in"
	inboxPaused       = "automation paused"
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
	told := map[string]bool{}
	for _, ev := range expired {
		if !told[ev.UserID] {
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
		before, err := s.EventStores.GetTriggerRegistration(ctx, reg.TriggerID)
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
	store.TriggerEventExtStore
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

// NewLaunchLedger is the ledger over db, publishing through pub.
func NewLaunchLedger(db orm.Context, pub core.UpdatePublisher) LaunchLedger {
	return LaunchLedger{TriggerEventExtStore: store.NewTriggerEventExtStore(db), db: db, inbox: chatupdates.NewFromORM(db, db, pub)}
}

func (l LaunchLedger) UpdateTriggerEventOutcome(ctx context.Context, id string, outcome core.TriggerEventOutcome, detail string, chatID *string) error {
	if err := l.TriggerEventExtStore.UpdateTriggerEventOutcome(ctx, id, outcome, detail, chatID); err != nil {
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
