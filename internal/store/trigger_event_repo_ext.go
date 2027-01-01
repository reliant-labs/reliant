// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for TriggerEvent. The generated trigger_event_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: triggerEventRepo (a *crud.Repo[TriggerEvent]) and the
//     package-level GetTriggerEventByID / ListTriggerEvent / CreateTriggerEvent / UpdateTriggerEvent / DeleteTriggerEvent
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     TriggerEvent struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindTriggerEventBy(ctx context.Context, db orm.Context, /* args */) ([]*TriggerEvent, error) {
//		var rows []*TriggerEvent
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("trigger_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveTriggerEvents(ctx context.Context, db orm.Context) ([]*TriggerEvent, error) {
//		return ListTriggerEvent(ctx, db, orm.WhereEq("trigger_id", true))
//	}
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/forge/pkg/crud"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// defaultTriggerEventLimit bounds an unspecified limit. An unbounded history
// query is never what a caller wants here: the firing log grows once per
// scheduled tick forever.
const defaultTriggerEventLimit = 50

// TriggerEventDetailRemoved is the outcome_detail of an event whose run's
// error was deleted with the run's chat (singleChatPurgeSteps).
const TriggerEventDetailRemoved = "the details were removed with the deleted chat"

// deletedChatEventSQL is true of a firing, aliased e, whose run's chat has
// been deleted: a launched firing names its chat until the chat row goes
// (chat_id is ON DELETE SET NULL). What a replay is offered
// (listTriggerEventsSQL) and what one may name (TriggerEventChatDeleted) both
// read it.
const deletedChatEventSQL = `(e.outcome = 'launched' AND e.chat_id IS NULL)`

// TriggerEventChatDeleted reports whether userID's event eventID is one whose
// run's chat has been deleted. An event that is not theirs, or that does not
// exist, is not.
func TriggerEventChatDeleted(ctx context.Context, db orm.Context, userID, eventID string) (bool, error) {
	var deleted bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM trigger_events e WHERE e.id = ?0 AND e.user_id = ?1 AND `+deletedChatEventSQL+`)`,
		eventID, userID).Scan(ctx, &deleted); err != nil {
		return false, fmt.Errorf("failed to check the chat of a trigger event: %w", err)
	}
	return deleted, nil
}

// automationEventKinds are the kinds only an automation records: none can be
// recorded again once its trigger is gone.
var automationEventKinds = []core.TriggerEventKind{
	core.TriggerEventKindSchedule, core.TriggerEventKindWebhook, core.TriggerEventKindIntegration,
	core.TriggerEventKindWorkflowEvent, core.TriggerEventKindRecordDue,
}

// eventKindsSQL is kinds as an SQL list.
func eventKindsSQL(kinds []core.TriggerEventKind) string {
	quoted := make([]string, len(kinds))
	for i, kind := range kinds {
		quoted[i] = "'" + string(kind) + "'"
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// digestKeyPrefix starts a key held as a digest (digestEventKey). No
// key a caller gives starts with it: start_run's start with "key:" or a chat
// id, a webhook's and an integration's with their trigger's id, and both ids
// are UUIDs.
const digestKeyPrefix = "sha256:"

// digestedKeyKinds are the kinds whose events' keys may be held as a digest:
// those whose key a caller or a source writes (start_run's caller, a webhook's
// sender, an integration's source).
//
// Lookups and inserts find a key in either form. Nothing here writes a digest:
// every server has to read them before one may write them.
var digestedKeyKinds = []core.TriggerEventKind{
	core.TriggerEventKindAgentStartRun, core.TriggerEventKindWebhook, core.TriggerEventKindIntegration,
}

// digestEventKey is the digest form of key.
func digestEventKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return digestKeyPrefix + hex.EncodeToString(sum[:])
}

// TriggerEventKeys is every form an event of kind may hold key in: key itself
// and, for digestedKeyKinds, its digest.
func TriggerEventKeys(kind core.TriggerEventKind, key string) []string {
	if slices.Contains(digestedKeyKinds, kind) {
		return []string{key, digestEventKey(key)}
	}
	return []string{key}
}

// InsertTriggerEventIfAbsent records a firing, reporting created=false when a
// row for its (kind, dedupe_key) already existed. DO NOTHING rather than DO
// UPDATE: the first row for a key is the authoritative record of intent, and
// a retry must not overwrite its outcome. "A chat starts exactly once" and "a
// retried scheduled fire launches once" are the same database constraint, and
// the affected-row count is how a caller learns which side of it it landed on.
//
// An event may hold the key as a digest (digestedKeyKinds), which the
// constraint does not compare with ev's. So a row that went in is checked
// against the digest and taken back when it is there. The check comes after
// the insert, as its own statement: two rows cannot both hold the key itself,
// so an insert that a rewrite of the key was in the way of succeeds only once
// the rewrite has committed. Under READ COMMITTED the check then sees the
// digest it left. A caller's SERIALIZABLE snapshot may still show the event
// under the key itself; locking that outdated version fails with 40001, and
// the caller's transaction runs again.
func InsertTriggerEventIfAbsent(ctx context.Context, db orm.Context, ev *core.TriggerEvent) (bool, error) {
	if ev == nil {
		return false, fmt.Errorf("trigger event cannot be nil")
	}
	if ev.DedupeKey == "" {
		// An empty dedupe key would make every firing of this kind collide
		// with every other one, which is far worse than a missing row: the
		// second real firing would silently report "already launched".
		return false, fmt.Errorf("trigger event dedupe key cannot be empty")
	}
	row, err := triggerEventFromCore(ev)
	if err != nil {
		return false, err
	}
	if !slices.Contains(digestedKeyKinds, ev.Kind) {
		return insertTriggerEventRow(ctx, db, row)
	}
	created := false
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		if created, err = insertTriggerEventRow(ctx, db, row); err != nil || !created {
			return err
		}
		var recorded []string
		if err := db.Bun().NewRaw(`SELECT id FROM trigger_events WHERE kind = ? AND dedupe_key IN (?) AND id <> ? FOR KEY SHARE`,
			ev.Kind, orm.ArgList(TriggerEventKeys(ev.Kind, ev.DedupeKey)), row.ID).Scan(ctx, &recorded); err != nil {
			return fmt.Errorf("failed to check for the digest of a trigger event's key: %w", err)
		}
		if len(recorded) == 0 {
			return nil
		}
		created = false
		if _, err := db.Bun().NewRaw(`DELETE FROM trigger_events WHERE id = ?`, row.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to take back a repeated trigger event: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return created, nil
}

func insertTriggerEventRow(ctx context.Context, db orm.Context, row *TriggerEvent) (bool, error) {
	res, err := db.Bun().NewInsert().Model(row).
		On("CONFLICT (kind, dedupe_key) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to create trigger event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// AdmitTriggerEvent records an inbound event under its declaration's
// admission rules (core.TriggerEventAdmission) and returns the row now
// standing for it: ev as admitted when created, else the row already recorded
// under its key (a redelivery). With no rules it is InsertTriggerEventIfAbsent.
//
// The rules read what other firings of the trigger recorded, so the read and
// the insert are one transaction under the trigger's advisory lock
// (admitTriggerEventLockKey): two replicas admitting the trigger's events at
// once take turns, and each reads the rows the one before it committed, so
// they cannot both see room under its rate limit or both miss the other's
// dedupe key. A lock rather than SERIALIZABLE because the contended case is a
// storm, many events for one trigger at once, where SERIALIZABLE would abort
// all but one per round and run out of retries.
func AdmitTriggerEvent(ctx context.Context, db orm.Context, ev *core.TriggerEvent, adm core.TriggerEventAdmission) (stored *core.TriggerEvent, created bool, err error) {
	if ev == nil {
		return nil, false, fmt.Errorf("trigger event cannot be nil")
	}
	if !adm.Active() {
		if created, err = InsertTriggerEventIfAbsent(ctx, db, ev); err != nil || created {
			return ev, created, err
		}
		stored, err = GetTriggerEventByDedupe(ctx, db, ev.Kind, ev.DedupeKey)
		return stored, false, err
	}
	err = db.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
		stored, created, err = admitTriggerEvent(tx, db, ev, adm)
		return err
	})
	return stored, created, err
}

// admitTriggerEventLockKey is the advisory lock admissions of one trigger's
// events take turns under.
// triggerLeftSource reports whether the trigger moved to another org since its
// event's accept read it, and the event came through what the move left behind:
// a connection it cleared, or an org's GitHub App installation. It holds the row
// FOR SHARE, which the move's write conflicts with, so the event is recorded
// wholly before the move, which then skips it (skipMovedTriggerEvents), or
// wholly after it. A trigger that is gone did not move.
func triggerLeftSource(tx context.Context, db orm.Context, id string, src core.TriggerEventSource) (bool, error) {
	var left bool
	err := db.Bun().NewRaw(`SELECT org_id IS DISTINCT FROM ?1::text
	AND (connection_id IS DISTINCT FROM ?2::text OR COALESCE(config ->> ?3, '') <> '')
FROM triggers WHERE id = ?0 FOR SHARE`, id, src.OrgID, src.ConnectionID, core.ActivationInstallationKey).Scan(tx, &left)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check where a trigger listens: %w", err)
	}
	return left, nil
}

func admitTriggerEventLockKey(triggerID string) string { return "trigger-admission:" + triggerID }

// admitTriggerEvent is AdmitTriggerEvent's body, run inside the caller's READ
// COMMITTED transaction (RecordDeliveryTriggerEvent's too): after the lock,
// every statement reads what the admissions before it committed. It works on
// a copy of ev, so a caller's retry starts from the event as it arrived.
func admitTriggerEvent(tx context.Context, db orm.Context, ev *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	row := *ev
	if row.CreatedAt.IsZero() {
		row.CreatedAt = time.Now().UTC()
	}
	moved := false
	if adm.Source != nil && row.TriggerID != nil {
		var err error
		if moved, err = triggerLeftSource(tx, db, *row.TriggerID, *adm.Source); err != nil {
			return nil, false, err
		}
	}
	if (adm.DeliveryKey != "" || adm.MaxRuns > 0) && row.TriggerID != nil {
		if _, err := db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`,
			admitTriggerEventLockKey(*row.TriggerID)).Exec(tx); err != nil {
			return nil, false, fmt.Errorf("lock trigger admission: %w", err)
		}
	}
	// Resolve delivery identity before any declaration or capacity decision.
	// The fallback also covers receipts written before delivery_key existed.
	if adm.DeliveryKey != "" {
		var first TriggerEvent
		err := db.Bun().NewSelect().Model(&first).
			Where("kind = ?", row.Kind).
			Where("(delivery_key IN (?0) OR dedupe_key IN (?0))", orm.ArgList(TriggerEventKeys(row.Kind, adm.DeliveryKey))).Limit(1).Scan(tx)
		switch {
		case err == nil:
			stored, err := triggerEventToCore(&first)
			return stored, false, err
		case !errors.Is(err, sql.ErrNoRows):
			return nil, false, err
		}
	}
	// rekey moves the row off the declared dedupe key, which only the event
	// that runs may hold.
	rekey := func() {
		if adm.DeliveryKey != "" {
			row.DedupeKey = adm.DeliveryKey
		}
	}
	switch {
	case row.Outcome != core.TriggerEventPending:
		// Its filters already settled it: recorded with their verdict,
		// never as the declared event.
		rekey()
	case moved:
		rekey()
		row.Outcome, row.OutcomeDetail = core.TriggerEventSkipped, core.TriggerEventOrgMovedDetail
	case adm.DeliveryKey != "" && adm.DeliveryKey != row.DedupeKey:
		first, err := GetTriggerEventByDedupe(tx, db, row.Kind, row.DedupeKey)
		switch {
		case err == nil:
			rekey()
			row.Outcome, row.OutcomeDetail = core.TriggerEventSkipped, core.DeduplicatedDetail(first.ID)
		case !errors.Is(err, core.ErrTriggerEventNotFound):
			return nil, false, err
		}
	}
	if row.Outcome == core.TriggerEventPending && adm.MaxRuns > 0 && row.TriggerID != nil {
		n, err := countAdmittedTriggerEvents(tx, db, *row.TriggerID, row.CreatedAt.Add(-adm.Window))
		if err != nil {
			return nil, false, err
		}
		if n >= adm.MaxRuns {
			rekey()
			row.Outcome, row.OutcomeDetail = core.TriggerEventSkipped, core.RateLimitedDetail(adm.MaxRuns, adm.Window)
		}
	}
	created, err := InsertTriggerEventIfAbsent(tx, db, &row)
	if err == nil && created && adm.DeliveryKey != "" {
		_, err = db.Bun().NewRaw(`UPDATE trigger_events SET delivery_key = ? WHERE id = ?`, adm.DeliveryKey, row.ID).Exec(tx)
	}
	if err != nil || created {
		return &row, created, err
	}
	stored, err := GetTriggerEventByDedupe(tx, db, row.Kind, row.DedupeKey)
	return stored, false, err
}

// countAdmittedTriggerEvents counts the trigger's firings that launched or are
// about to (pending) created after since. Served by
// idx_trigger_events_trigger_admitted.
func countAdmittedTriggerEvents(ctx context.Context, db orm.Context, triggerID string, since time.Time) (int, error) {
	var n int
	err := db.Bun().NewRaw(`SELECT count(*) FROM trigger_events
		WHERE trigger_id = ? AND outcome IN ('pending', 'launched') AND created_at > ?`,
		triggerID, since).Scan(ctx, &n)
	if err != nil {
		return 0, fmt.Errorf("count admitted trigger events: %w", err)
	}
	return n, nil
}

// GetTriggerEventByDedupe returns the firing recorded for (kind, dedupeKey),
// or core.ErrTriggerEventNotFound. One that holds the key's digest is found
// too (digestedKeyKinds).
func GetTriggerEventByDedupe(ctx context.Context, db orm.Context, kind core.TriggerEventKind, dedupeKey string) (*core.TriggerEvent, error) {
	if dedupeKey == "" {
		return nil, fmt.Errorf("trigger event dedupe key cannot be empty")
	}
	return firstTriggerEvent(ctx, db, "get trigger event by dedupe key",
		orm.WhereEq(TriggerEventFieldKind, kind),
		orm.WhereIn(TriggerEventFieldDedupeKey, TriggerEventKeys(kind, dedupeKey)))
}

// GetTriggerEventByChatID returns the chat's launch event — the earliest
// event that references it — or core.ErrTriggerEventNotFound. Served by
// idx_trigger_events_chat.
func GetTriggerEventByChatID(ctx context.Context, db orm.Context, chatID string) (*core.TriggerEvent, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return firstTriggerEvent(ctx, db, "get trigger event by chat id",
		orm.WhereEq(TriggerEventFieldChatID, chatID),
		orm.WithOrderBy(TriggerEventFieldCreatedAt, orm.Asc),
		orm.WithOrderBy(TriggerEventFieldID, orm.Asc))
}

// GetTriggerEventByChat returns the event of the given kind that launched a
// chat, or core.ErrTriggerEventNotFound. The oldest wins: a chat is launched
// once, and a later row naming it can only be a replay. Served by
// idx_trigger_events_chat.
func GetTriggerEventByChat(ctx context.Context, db orm.Context, kind core.TriggerEventKind, chatID string) (*core.TriggerEvent, error) {
	if chatID == "" {
		return nil, errors.New("chat ID cannot be empty")
	}
	return firstTriggerEvent(ctx, db, "get trigger event by chat",
		orm.WhereEq(TriggerEventFieldKind, kind),
		orm.WhereEq(TriggerEventFieldChatID, chatID),
		orm.WithOrderBy(TriggerEventFieldOccurredAt, orm.Asc),
		orm.WithOrderBy(TriggerEventFieldID, orm.Asc))
}

// GetLatestTriggerEvent returns the trigger's newest firing, of the given
// outcome when outcome is set, or (nil, nil) when it has none: "no events
// yet" is the ordinary state of a trigger that has never fired, and of the
// overlap check's first run. The overlap check ("is this trigger's previous
// run still going?") asks for the latest launched event; the detail view for
// the latest of any outcome.
func GetLatestTriggerEvent(ctx context.Context, db orm.Context, triggerID string, outcome *core.TriggerEventOutcome) (*core.TriggerEvent, error) {
	if triggerID == "" {
		return nil, errors.New("trigger ID cannot be empty")
	}
	opts := []orm.QueryOption{orm.WhereEq(TriggerEventFieldTriggerID, triggerID)}
	if outcome != nil {
		opts = append(opts, orm.WhereEq(TriggerEventFieldOutcome, *outcome))
	}
	opts = append(opts,
		orm.WithOrderBy(TriggerEventFieldOccurredAt, orm.Desc),
		orm.WithOrderBy(TriggerEventFieldID, orm.Desc))
	ev, err := firstTriggerEvent(ctx, db, "get latest trigger event", opts...)
	if errors.Is(err, core.ErrTriggerEventNotFound) {
		return nil, nil
	}
	return ev, err
}

// firstTriggerEvent is the first event opts select, or
// core.ErrTriggerEventNotFound.
func firstTriggerEvent(ctx context.Context, db orm.Context, what string, opts ...orm.QueryOption) (*core.TriggerEvent, error) {
	rows, err := ListTriggerEvent(ctx, db, append(opts, orm.WithLimit(1))...)
	if err != nil {
		return nil, fmt.Errorf("failed to %s: %w", what, err)
	}
	if len(rows) == 0 {
		return nil, core.ErrTriggerEventNotFound
	}
	return triggerEventToCore(rows[0])
}

// countLiveLaunchedRunsSQL counts the chats the user launched through this
// kind of event whose ROOT run is still live: pending (1), active (2), or
// stopped-because-paused (state 3, stop reason 3). The inner joins drop
// events whose chat was deleted or never got a root workflow, neither of
// which can be running.
const countLiveLaunchedRunsSQL = `SELECT count(*) FROM trigger_events e
JOIN chats c ON c.id = e.chat_id
JOIN workflows w ON w.id = c.workflow_id
WHERE e.user_id = ?0
  AND e.kind = ?1
  AND e.outcome = 'launched'
  AND (w.state IN (1, 2) OR (w.state = 3 AND w.stop_reason = 3))`

// CountLiveLaunchedRuns counts the user's chats launched by an event of the
// given kind whose root run is still live.
func CountLiveLaunchedRuns(ctx context.Context, db orm.Context, userID string, kind core.TriggerEventKind) (int, error) {
	var count int
	if err := db.Bun().NewRaw(countLiveLaunchedRunsSQL, userID, string(kind)).Scan(ctx, &count); err != nil {
		return 0, fmt.Errorf("failed to count live launched runs: %w", err)
	}
	return count, nil
}

// UpdateTriggerEventOutcome records a firing's outcome and the chat it
// launched (nil for none), or returns core.ErrTriggerEventNotFound.
func UpdateTriggerEventOutcome(ctx context.Context, db orm.Context, id string, outcome core.TriggerEventOutcome, detail string, chatID *string) error {
	if id == "" {
		return fmt.Errorf("trigger event ID cannot be empty")
	}
	row := &TriggerEvent{ID: id, Outcome: outcome, OutcomeDetail: detail, ChatID: chatID}
	return writeTriggerEvent(ctx, db, row, "outcome",
		TriggerEventFieldOutcome, TriggerEventFieldOutcomeDetail, TriggerEventFieldChatID)
}

// UpdateTriggerEventPayload replaces a firing's payload, or returns
// core.ErrTriggerEventNotFound.
func UpdateTriggerEventPayload(ctx context.Context, db orm.Context, id string, payload map[string]any) error {
	if id == "" {
		return fmt.Errorf("trigger event ID cannot be empty")
	}
	encoded, err := triggerJSONObject(payload)
	if err != nil {
		return fmt.Errorf("marshal trigger event payload: %w", err)
	}
	return writeTriggerEvent(ctx, db, &TriggerEvent{ID: id, Payload: encoded}, "payload", TriggerEventFieldPayload)
}

func writeTriggerEvent(ctx context.Context, db orm.Context, row *TriggerEvent, what string, fields ...string) error {
	err := UpdateTriggerEventMasked(ctx, db, row, fields, crud.NoReadBack())
	if errors.Is(err, svcerr.ErrNotFound) {
		return core.ErrTriggerEventNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to update trigger event %s: %w", what, err)
	}
	return nil
}

// setLaunchEventRunStatusSQL records how the run a trigger fired ended, on
// the chat's launch event (the same earliest-event rule as
// GetTriggerEventByChatID).
const setLaunchEventRunStatusSQL = `UPDATE trigger_events SET run_status = ?0::text
WHERE id = (
	SELECT l.id FROM trigger_events l
	WHERE l.chat_id = ?1::text
	ORDER BY l.created_at ASC, l.id ASC
	LIMIT 1
)`

// SetLaunchEventRunFailureDetail records the launch run's diagnostic on its
// own launch event, so a later human turn cannot change the failure health.
// The event is asked for its chat again once its row is held: a chat deleted
// meanwhile has taken its details with it.
func SetLaunchEventRunFailureDetail(ctx context.Context, db orm.Context, chatID, detail string) error {
	_, err := db.Bun().NewRaw(`UPDATE trigger_events SET outcome_detail = ?0::text
WHERE id = (SELECT id FROM trigger_events WHERE chat_id = ?1::text ORDER BY created_at ASC, id ASC LIMIT 1)
AND chat_id = ?1::text AND outcome = 'launched'`, detail, chatID).Exec(ctx)
	return err
}

// SetLaunchEventRunStatus records status (a core.TriggerRun* value) on
// chatID's launch event. A chat with no launch event is not an error: there
// is nothing to record against.
func SetLaunchEventRunStatus(ctx context.Context, db orm.Context, chatID, status string) error {
	if _, err := db.Bun().NewRaw(setLaunchEventRunStatusSQL, status, chatID).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record launch event run status: %w", err)
	}
	return nil
}

// SetLaunchEventRunOutcome records outcome (a core.RunOutcome* value) on
// chatID's launch event, beside its run_status (the same earliest-event rule).
// A chat with no launch event is not an error.
func SetLaunchEventRunOutcome(ctx context.Context, db orm.Context, chatID, outcome string) error {
	if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET run_outcome = ?0::text
WHERE id = (SELECT id FROM trigger_events WHERE chat_id = ?1::text ORDER BY created_at ASC, id ASC LIMIT 1)`, outcome, chatID).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record launch event run outcome: %w", err)
	}
	return nil
}

// launchRunMovesInboxSQL reads chatID's launch event (the same earliest-event
// rule) and the newest firing of its trigger before it that ended in a success
// or a failure, by triggers.resolveFiring's rules: a skip is neither.
const launchRunMovesInboxSQL = `
WITH me AS (
	SELECT l.id, l.user_id, l.trigger_id, l.occurred_at, l.run_status,
		(l.run_status = 'failed' OR COALESCE(l.run_outcome = 'failure_handled', false)) AS failed,
		COALESCE(l.run_outcome = 'skipped', false) AS skipped
	FROM trigger_events l
	WHERE l.chat_id = $1
	ORDER BY l.created_at ASC, l.id ASC
	LIMIT 1
)
SELECT me.user_id, COALESCE(me.failed OR (me.run_status = 'completed' AND NOT me.skipped AND (
	SELECT x.outcome = 'failed' OR x.run_status = 'failed' OR COALESCE(x.run_outcome = 'failure_handled', false)
	FROM trigger_events x
	WHERE x.trigger_id = me.trigger_id
	  AND (x.occurred_at, x.id) < (me.occurred_at, me.id)
	  AND x.outcome <> 'skipped'
	  AND (x.outcome = 'failed' OR (x.outcome = 'launched' AND x.run_status IN ('completed', 'failed')
	       AND x.run_outcome IS DISTINCT FROM 'skipped'))
	ORDER BY x.occurred_at DESC, x.id DESC
	LIMIT 1)), false)
FROM me WHERE me.trigger_id IS NOT NULL`

// LaunchRunMovesInbox reports whether the recorded end of the run that launched
// chatID can move its automation in its owner's Inbox, and who that owner is: a
// failure adds or extends the "failing" item, and a success removes it when the
// firing before it had failed. "" for a chat no trigger launched.
func LaunchRunMovesInbox(ctx context.Context, db orm.Context, chatID string) (userID string, moves bool, err error) {
	err = db.QueryRow(ctx, launchRunMovesInboxSQL, chatID).Scan(&userID, &moves)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("failed to read whether the launch run moves the inbox: %w", err)
	}
	return userID, moves, nil
}

// LaunchEndsFailures returns the owner of the launched event id when the
// firing of its trigger before it, skips aside, had failed to launch: the
// launch then takes the trigger's "launch failed" item out of the Inbox. ""
// when it takes none.
func LaunchEndsFailures(ctx context.Context, db orm.Context, id string) (userID string, err error) {
	err = db.QueryRow(ctx, `
SELECT me.user_id FROM trigger_events me
WHERE me.id = $1 AND (
	SELECT x.outcome FROM trigger_events x
	WHERE x.trigger_id = me.trigger_id AND (x.occurred_at, x.id) < (me.occurred_at, me.id)
	  AND x.outcome <> 'skipped' AND x.outcome IN ('failed', 'launched')
	ORDER BY x.occurred_at DESC, x.id DESC
	LIMIT 1) = 'failed'`, id).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to read whether a launch ends its trigger's failures: %w", err)
	}
	return userID, nil
}

// The pending-event statements below spell `outcome = 'pending'` into the SQL
// rather than binding it: it is idx_trigger_events_pending's partial-index
// predicate, which the planner must see at plan time, and for the claim and
// settle it is the guard that makes them conditional.

// CapacityHeadRedriveInterval is how long a waiting capacity head whose scope
// freed no slot goes between redrives (ListStalePendingTriggerEvents): the
// safety net for capacity freed without a released or parked row to show it.
const CapacityHeadRedriveInterval = 5 * time.Minute

// ListStalePendingTriggerEvents returns inbound events recorded but not yet
// settled, older than the cutoff, oldest first: the fire workflow for them was
// never started (the receiver crashed between the insert and the start) or
// died. The redriver restarts their fires. Served by idx_trigger_events_pending.
func ListStalePendingTriggerEvents(ctx context.Context, db orm.Context, olderThan time.Time, limit int) ([]*core.TriggerEvent, error) {
	if limit <= 0 {
		limit = defaultTriggerEventLimit
	}
	// Ordinary delivery recovery has its own budget. Capacity recovery rotates
	// one head per queue by last-attempt time, so a large blocked pool cannot
	// monopolize every tenant's redrive or expiry sweep. An unbound launch is a
	// candidate only while it still holds its slot: a released one has nothing
	// left to recover, and redriving it forever would starve the heads. A
	// scope keeps one queue per placement target (capacityTargetOf), so each
	// target's head is redriven: a head whose machine pool is full never hides
	// the head of another pool's queue (bug 91fc4fc4). A head is the first
	// by declared priority, then arrival: a nominee, not the verdict. The
	// redriver knows neither the per-key cap nor concurrency.max_aged_priority,
	// so the firing the scope admits next can be another one. The nominee's
	// fire then declines and hands it the turn (triggers.capacityWake.wakeNext,
	// and keepPoolTurn when its machine pool is full).
	//
	// A head is due when its scope has changed since it was last redriven:
	// it was never redriven (a new head), or a run of its scope released its
	// slot or parked on a provider after that (trigger_events_capacity_freed).
	// A full scope that freed nothing would only decline its head again, and
	// each such fire is a Temporal workflow and a launch attempt: prod redrove
	// every waiting head every pass, ~2 a minute per scope, ~85% of them to
	// decline (2026-11-26). What frees capacity without a row saying so (a
	// raised max_running, a deleted run row) is caught by
	// CapacityHeadRedriveInterval, the safety net.
	var rows []*TriggerEvent
	err := db.Bun().NewRaw(`WITH ordinary AS (
 SELECT id FROM trigger_events WHERE capacity_order IS NULL AND outcome = 'pending' AND created_at < ?0
 ORDER BY created_at,id LIMIT ?1
), heads AS (
 SELECT DISTINCT ON (event.user_id,event.capacity_project_id,event.capacity_workflow_ref,`+capacityTargetOf("event")+`)
  event.id,event.user_id,event.capacity_project_id,event.capacity_workflow_ref,event.capacity_redriven_at,event.created_at
 FROM trigger_events event WHERE event.capacity_order IS NOT NULL AND event.created_at < ?0
 AND event.outcome = 'pending'
 ORDER BY event.user_id,event.capacity_project_id,event.capacity_workflow_ref,`+capacityTargetOf("event")+`,`+capacityAdmissionOrderOf("event", "NULL::bigint")+`
), due AS (
 SELECT h.id,h.capacity_redriven_at,h.created_at FROM heads h
 WHERE h.capacity_redriven_at IS NULL
 OR h.capacity_redriven_at < now() - make_interval(secs => ?2)
 OR EXISTS (
  SELECT 1 FROM trigger_events freed
  WHERE freed.user_id = h.user_id AND freed.capacity_project_id = h.capacity_project_id
  AND freed.capacity_workflow_ref = h.capacity_workflow_ref
  AND freed.capacity_order IS NOT NULL AND (freed.capacity_released_at IS NOT NULL OR freed.capacity_parked_at IS NOT NULL)
  AND GREATEST(freed.capacity_released_at, freed.capacity_parked_at) >= h.capacity_redriven_at)
), candidates AS (
 SELECT id,capacity_redriven_at,created_at FROM due
 UNION ALL
 SELECT id,capacity_redriven_at,created_at FROM trigger_events
 WHERE capacity_order IS NOT NULL AND outcome='launched' AND capacity_first_run_id IS NULL AND NOT capacity_released
 AND created_at < ?0
), selected AS (
 SELECT id FROM candidates ORDER BY capacity_redriven_at NULLS FIRST,created_at,id LIMIT ?1
), touched AS (
 UPDATE trigger_events SET capacity_redriven_at = now() WHERE id IN (SELECT id FROM selected) RETURNING id
)
SELECT `+columnsOf[TriggerEvent]("event")+` FROM trigger_events event WHERE event.id IN (SELECT id FROM ordinary UNION ALL SELECT id FROM touched)
ORDER BY event.created_at,event.id`, olderThan, limit, CapacityHeadRedriveInterval.Seconds()).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list pending trigger events: %w", err)
	}
	out := make([]*core.TriggerEvent, 0, len(rows))
	for _, row := range rows {
		ev, err := triggerEventToCore(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// ExpirePendingTriggerCapacityEvents settles as failed, with detail, the
// events still waiting for workflow capacity that were recorded before
// recordedBefore: at most limit of them, oldest first. It returns the events
// it settled, as they are now, so each can be accounted for (the redriver
// opens a trigger.fire span per event).
//
// It sweeps every waiting event, not the scope heads
// ListStalePendingTriggerEvents returns: a head is chosen by priority, so a
// low-priority event behind a steady stream of higher ones is never a head,
// and would otherwise never expire. A waiting event holds no slot, so settling
// one frees nothing. Conditional on pending, like SettlePendingTriggerEvent,
// so it never overwrites a launch that won a race.
func ExpirePendingTriggerCapacityEvents(ctx context.Context, db orm.Context, recordedBefore time.Time, detail string, limit int) ([]*core.TriggerEvent, error) {
	if limit <= 0 {
		limit = defaultTriggerEventLimit
	}
	var rows []*TriggerEvent
	err := db.Bun().NewRaw(`UPDATE trigger_events SET outcome = ?0, outcome_detail = ?1
WHERE id IN (
 SELECT id FROM trigger_events WHERE capacity_order IS NOT NULL AND outcome = 'pending' AND created_at < ?2
 ORDER BY created_at, id LIMIT ?3
) AND outcome = 'pending'
RETURNING `+columnsOf[TriggerEvent]("trigger_events"), core.TriggerEventFailed, detail, recordedBefore.UTC(), limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to expire waiting trigger events: %w", err)
	}
	out := make([]*core.TriggerEvent, 0, len(rows))
	for _, row := range rows {
		ev, err := triggerEventToCore(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// ClaimPendingTriggerEvent adopts an inbound event the receiver recorded: the
// row moves from pending to launched (chat attached later in the same
// transaction) and takes the launch's start record as its payload. The
// outcome predicate is what makes two concurrent fires of one event launch it
// once: the loser updates zero rows, and reports claimed=false.
//
// def is the workflow definition the claiming fire resolved. It is written in
// the same guarded statement, so only the fire that wins the claim records
// what it launched against; nil keeps the definition recorded at intake.
func ClaimPendingTriggerEvent(ctx context.Context, db orm.Context, id string, payload map[string]any, def *core.TriggerEventDefinition) (bool, error) {
	encoded, err := triggerJSONObject(payload)
	if err != nil {
		return false, fmt.Errorf("marshal trigger event payload: %w", err)
	}
	definition, err := triggerEventDefinitionJSON(def)
	if err != nil {
		return false, err
	}
	res, err := db.Bun().NewUpdate().Model((*TriggerEvent)(nil)).
		Set("outcome = 'launched'").
		Set("outcome_detail = ''").
		Set("payload = ?", string(encoded)).
		Set("definition = COALESCE(?::jsonb, definition)", definition).
		Where("id = ?", id).
		Where("outcome = 'pending'").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to claim pending trigger event: %w", err)
	}
	return oneRowTouched(res)
}

// SettlePendingTriggerEvent records the verdict on an inbound event that did
// NOT launch. Conditional on pending, so it can never overwrite a launch that
// won a race; settled=false means it did not apply.
//
// def is the workflow definition the settling fire resolved, written under
// the same guard so a fire that lost the race never rewrites the winner's;
// nil keeps the definition already recorded.
func SettlePendingTriggerEvent(ctx context.Context, db orm.Context, id string, outcome core.TriggerEventOutcome, detail string, def *core.TriggerEventDefinition) (bool, error) {
	definition, err := triggerEventDefinitionJSON(def)
	if err != nil {
		return false, err
	}
	res, err := db.Bun().NewUpdate().Model((*TriggerEvent)(nil)).
		Set("outcome = ?", outcome).
		Set("outcome_detail = ?", detail).
		Set("definition = COALESCE(?::jsonb, definition)", definition).
		Where("id = ?", id).
		Where("outcome = 'pending'").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to settle pending trigger event: %w", err)
	}
	return oneRowTouched(res)
}

func oneRowTouched(res sql.Result) (bool, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// triggerFiringRow is a trigger_events row with the run it launched, as the
// three firing reads select it. The run columns are NULL unless the firing
// joined a chat that still exists.
type triggerFiringRow struct {
	TriggerEvent
	RunChatID         *string `bun:"run_chat_id"`
	RunTitle          *string `bun:"run_title"`
	RunRootState      *int32  `bun:"run_root_state"`
	RunRootStopReason *int32  `bun:"run_root_stop_reason"`
	RunDisplayState   int32   `bun:"run_display_state"`
}

// triggerFiringRunColumns is the run a firing launched, for the firing reads
// below. run_display_state is the SAME table as ListRuns' — keep the two in
// step. It is meaningful only when run_chat_id is set.
const triggerFiringRunColumns = `c.id AS run_chat_id,
	c.title AS run_title,
	rw.state AS run_root_state,
	rw.stop_reason AS run_root_stop_reason,
	COALESCE(c.display_state, 1)::integer AS run_display_state`

// triggerFiringRunJoin joins each firing e to the run it launched, as c (its
// chat) and rw (the chat's root workflow), for triggerFiringRunColumns.
//
// The chat is a LATERAL probe of chats_with_activity by id, LIMIT 1 (id is
// the key, so it is the same row), never a join the planner may turn into a
// hash: hashing the view computes every chat's activity in the database. In
// prod (reliant#2736) the episode read hashed all 42,738 chats, three Seq
// Scans and 230-330ms on every Inbox read, to join 1,100 firings.
const triggerFiringRunJoin = `LEFT JOIN LATERAL (
	SELECT r.id, r.title, r.workflow_id, r.display_state FROM chats_with_activity r
	WHERE r.id = e.chat_id AND r.user_id = e.user_id
	LIMIT 1
) c ON true
LEFT JOIN workflows rw ON rw.id = c.workflow_id`

// listTriggerEventsSQL is one page of a trigger's firings, newest first,
// keyset on (occurred_at, id) so a firing recorded mid-pagination can neither
// repeat nor be skipped; two fires can share an occurred_at, and id breaks the
// tie. user_id scopes the rows even though the handler already checked
// ownership. Served by idx_trigger_events_trigger_occurred_id.
var listTriggerEventsSQL = `SELECT ` + columnsOf[TriggerEvent]("e") + `,
	` + triggerFiringRunColumns + `
FROM trigger_events e
` + triggerFiringRunJoin + `
WHERE e.trigger_id = ?0::text
	AND e.user_id = ?1::text
	AND (cardinality(?2::text[]) = 0 OR e.outcome = ANY(?2::text[]))
	AND (?3::timestamptz IS NULL
	     OR (e.occurred_at, e.id) < (?3::timestamptz, ?4::text))
	AND NOT (?6::boolean AND ` + deletedChatEventSQL + `)
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT ?5`

// ListTriggerEventsPage returns up to f.Limit of a trigger's firings, each
// with the run it launched, and whether more follow. It reads one row beyond
// the limit to learn that without a count.
func ListTriggerEventsPage(ctx context.Context, db orm.Context, f core.TriggerEventFilters) ([]*core.TriggerEventWithRun, bool, error) {
	if f.TriggerID == "" {
		return nil, false, fmt.Errorf("trigger ID cannot be empty")
	}
	if f.UserID == "" {
		return nil, false, fmt.Errorf("user ID cannot be empty")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultTriggerEventLimit
	}
	// Never nil: cardinality(NULL) is NULL, which would match no row.
	outcomes := make([]string, len(f.Outcomes))
	for i, o := range f.Outcomes {
		outcomes[i] = string(o)
	}
	var cursorAt *time.Time
	var cursorID *string
	if f.After != nil {
		cursorAt, cursorID = &f.After.OccurredAt, &f.After.ID
	}
	var rows []triggerFiringRow
	err := db.Bun().NewRaw(listTriggerEventsSQL,
		f.TriggerID, f.UserID, pgdialect.Array(outcomes), cursorAt, cursorID, orm.Arg(limit+1), f.Replayable).Scan(ctx, &rows)
	if err != nil {
		return nil, false, fmt.Errorf("failed to list trigger events: %w", err)
	}
	events, err := triggerFiringsToCore(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	return events, hasMore, nil
}

// listTriggerEventsByDeliverySQL is the integration firings of one trigger
// that recorded any of a set of source events: by the dedupe key a poll
// records them under (trigger_events_kind_dedupe_key_key), or by the
// delivery id in their payload for one whose declaration names its own key,
// within the window those events happened in
// (idx_trigger_events_trigger_occurred_id). user_id scopes the rows even
// though the handler already checked ownership.
var listTriggerEventsByDeliverySQL = `SELECT ` + columnsOf[TriggerEvent]("e") + `,
	` + triggerFiringRunColumns + `
FROM trigger_events e
` + triggerFiringRunJoin + `
WHERE e.trigger_id = ?0::text
	AND e.user_id = ?1::text
	AND e.kind = 'integration'
	AND (e.dedupe_key = ANY(?2::text[])
	     OR (e.occurred_at >= ?3::timestamptz AND e.payload->>'delivery_id' = ANY(?4::text[])))
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT ?5`

// ListTriggerEventsByDelivery returns the integration firings a trigger
// recorded for any of a set of source events, each with the run it launched:
// those whose dedupe key is one of dedupeKeys, and those since since whose
// payload's delivery_id is one of deliveryIDs. dedupeKeys holds each key in
// every form (TriggerEventKeys): an event may hold only the digest. A match
// preview joins them to the events it judged, to show what the trigger
// actually did with each.
func ListTriggerEventsByDelivery(ctx context.Context, db orm.Context, userID, triggerID string, dedupeKeys, deliveryIDs []string, since time.Time) ([]*core.TriggerEventWithRun, error) {
	if triggerID == "" {
		return nil, fmt.Errorf("trigger ID cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	if len(dedupeKeys) == 0 && len(deliveryIDs) == 0 {
		return nil, nil
	}
	// Never nil: = ANY(NULL) matches no row, which is right, but say so.
	if dedupeKeys == nil {
		dedupeKeys = []string{}
	}
	if deliveryIDs == nil {
		deliveryIDs = []string{}
	}
	var rows []triggerFiringRow
	err := db.Bun().NewRaw(listTriggerEventsByDeliverySQL,
		triggerID, userID, pgdialect.Array(dedupeKeys), since, pgdialect.Array(deliveryIDs),
		orm.Arg(len(dedupeKeys)+len(deliveryIDs))).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list trigger events by delivery: %w", err)
	}
	return triggerFiringsToCore(rows)
}

// triggerEventBodyColumns are the trigger_events columns that hold what a
// firing DELIVERED — the event body, who sent it, where it came from — rather
// than what became of it. A webhook or provider-event body runs to tens of KB.
var triggerEventBodyColumns = map[string]bool{"payload": true, "sender": true, "origin": true}

// triggerOutcomeColumns is columnsOf[TriggerEvent] with the body columns read
// as NULL, for the reads that only judge outcomes (health, failure streaks).
// Selecting and decoding the bodies there was most of ListInbox's time in
// prod: one user's 250-firing episode was 1.8 MB of JSON, transferred and
// unmarshalled into maps on every read (2026-10-23). The columns are still
// named, so the row shape — and every prepared statement — is unchanged.
//
// The match is on the field's bare name: SQLName is quoted (`"payload"`), so
// matching it never nulled anything, and every Inbox read shipped the bodies
// anyway until reliant#2736 (4.7 MB per episode read for one user).
func triggerOutcomeColumns(alias string) string {
	var b strings.Builder
	for i, f := range modelTables.Get(reflect.TypeFor[TriggerEvent]()).Fields {
		if i > 0 {
			b.WriteString(", ")
		}
		if triggerEventBodyColumns[f.Name] {
			b.WriteString("NULL::jsonb AS " + string(f.SQLName))
			continue
		}
		b.WriteString(alias + "." + string(f.SQLName))
	}
	return b.String()
}

// recentTriggerFiringsSQL is the newest ?2 firings of each named trigger, with
// their runs, in ONE query, selecting cols as the event's columns. This is
// what health and last_event are computed from, so listing N triggers costs
// one extra query rather than N.
//
// Each trigger's firings are read newest first from
// idx_trigger_events_trigger_occurred_id and stop at ?2: the cost is the
// rows returned. Ranking the whole history with row_number() instead read
// every firing the triggers ever had, and joined each to its run before
// keeping ten: 280ms for an automation with 20,000 runs, against 7ms.
//
// cols names the event's columns under an alias: the lateral read selects
// them as x's, and the outer select as e's.
func recentTriggerFiringsSQL(cols func(alias string) string) string {
	return `SELECT ` + cols("e") + `,
	` + triggerFiringRunColumns + `
FROM (SELECT DISTINCT unnest(?1::text[]) AS id) t
CROSS JOIN LATERAL (
	SELECT ` + cols("x") + ` FROM trigger_events x
	WHERE x.trigger_id = t.id AND x.user_id = ?0::text
	ORDER BY x.occurred_at DESC, x.id DESC
	LIMIT ?2::integer
) e
` + triggerFiringRunJoin + `
ORDER BY e.trigger_id, e.occurred_at DESC, e.id DESC`
}

// recentTriggerFiringsNewestBodySQL is recentTriggerFiringsSQL with the
// bodies (payload, sender, origin) and the definition read for each trigger's
// newest firing only, and NULL for the rest. Only the newest firing is ever
// shown (a trigger's last_event); the others are judged for health and
// failure detail, which read none of those columns. Reading them all was
// most of ListTriggers' CPU in prod (2026-11-27): 834 firings carrying 4.3 MB
// of payload JSON, each decoded into a map, for the ~90 that are rendered.
//
// The rank is computed over the capped walk (p), never beside it, as in
// inboxEpisodeSQL; a value the CASE drops is never detoasted, so the bodies
// of the other firings are neither decompressed nor sent.
var recentTriggerFiringsNewestBodySQL = `SELECT ` + columnsOf[TriggerEvent]("e") + `,
	` + triggerFiringRunColumns + `
FROM (SELECT DISTINCT unnest(?1::text[]) AS id) t
CROSS JOIN LATERAL (
	SELECT ` + newestBodyColumns("k") + ` FROM (
		SELECT ` + triggerEventColumnRefs("p") + `,
			row_number() OVER (ORDER BY p.occurred_at DESC, p.id DESC) AS newest_rank
		FROM (
			SELECT ` + columnsOf[TriggerEvent]("x") + ` FROM trigger_events x
			WHERE x.trigger_id = t.id AND x.user_id = ?0::text
			ORDER BY x.occurred_at DESC, x.id DESC
			LIMIT ?2::integer
		) p
	) k
) e
` + triggerFiringRunJoin + `
ORDER BY e.trigger_id, e.occurred_at DESC, e.id DESC`

// newestBodyColumns is every trigger_events column of alias, with the body
// columns and the definition kept only on the row whose newest_rank is 1.
func newestBodyColumns(alias string) string {
	var b strings.Builder
	for i, f := range modelTables.Get(reflect.TypeFor[TriggerEvent]()).Fields {
		if i > 0 {
			b.WriteString(", ")
		}
		col := alias + "." + string(f.SQLName)
		if triggerEventBodyColumns[f.Name] || inboxEpisodeOmittedNames[f.Name] {
			b.WriteString("CASE WHEN " + alias + ".newest_rank = 1 THEN " + col + " END AS " + string(f.SQLName))
			continue
		}
		b.WriteString(col)
	}
	return b.String()
}

var recentTriggerFiringsOutcomesSQL = recentTriggerFiringsSQL(triggerOutcomeColumns)

// InboxTriggerFiringsSQL returns the statements of RecentTriggerOutcomes and
// FiringsSinceLastSuccess, with bun's ?0 (user), ?1 (trigger ids) and ?2 (per
// trigger) placeholders, so a plan test runs the exact statements the Inbox
// does.
func InboxTriggerFiringsSQL() (recentOutcomes, sinceLastSuccess string) {
	return recentTriggerFiringsOutcomesSQL, firingsSinceLastSuccessSQL
}

// RecentTriggerFirings returns each named trigger's newest perTrigger firings
// (newest first, with their runs), keyed by trigger id. A trigger with no
// firings has no entry; triggers belonging to other users never appear. Only
// each trigger's newest firing carries its body and definition (the one a
// trigger shows as its last event); the older ones are read as
// RecentTriggerOutcomes reads them, with an empty Payload and nil Sender,
// Origin and Definition (recentTriggerFiringsNewestBodySQL).
func RecentTriggerFirings(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, errors.New("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list recent trigger firings", recentTriggerFiringsNewestBodySQL, userID, triggerIDs, perTrigger)
}

// RecentTriggerOutcomes is RecentTriggerFirings without the events' bodies:
// Payload is empty and Sender and Origin are nil. It is for a reader that
// judges health and never shows an event (the Inbox).
func RecentTriggerOutcomes(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list recent trigger outcomes", recentTriggerFiringsOutcomesSQL, userID, triggerIDs, perTrigger)
}

// firingsSinceLastSuccessSQL is every firing of each named trigger after its
// newest SUCCESS (a launched firing whose run completed, and did not complete
// only because its failure path ran, nor into a declared skip), newest first, capped at ?2 rows. A trigger with no success returns its whole history up to the
// cap. This is the failure episode: Go reads its length and its oldest
// failure from it, so the episode is not truncated at the 10-firing health
// window.
//
// "Completed" is the run the trigger fired (run_status), not whatever turn the
// chat is on now — the same rule triggers.resolveFiring applies — so a
// person's later reply in the chat neither ends nor extends the episode. A run
// that completed with run_outcome failure_handled — a node failed and the run
// went on past it (reliant#2753) — is not a success: resolveRecordedRun
// counts it a failure, so it must not end the episode either, or the streak
// would restart at every handled failure. Nor is one that completed with
// run_outcome skipped — it declared it did not do its work this time:
// resolveRecordedRun counts it a skip, which neither ends nor extends the
// streak, so ending the episode at it would split one outage in two at every
// skip. A completed run with no outcome (recorded before run_outcome existed)
// is still a success.
//
// The outcome is read on the at most ?2 firings the success search already
// holds, so it filters those rows and changes nothing about the index walks
// below.
//
// Per trigger, both halves walk idx_trigger_events_trigger_occurred_id newest
// first, and each reads at most ?2 firings:
//
//   - The newest success is looked for only among the newest ?2 firings. A
//     success older than those changes nothing: the episode is then the
//     newest ?2 firings either way. Unbounded, the search walked the whole
//     history of a trigger that had not succeeded lately, probing the run of
//     every launched firing on the way.
//   - The episode's lower bound is an index condition, so its walk stops at
//     the success. Written as `ls.id IS NULL OR (…) > (…)` it was a filter
//     instead: the walk passed the success and read the rest of the history
//     only to discard it. In prod (reliant#2736) that was 5,161 firings per
//     trigger, every trigger_events row the user had, 164k buffers, on every
//     Inbox read. With no success the bound is (-infinity, ”), below every
//     firing (occurred_at is NOT NULL, ids are not empty).
//
// Finding the success and the episode with DISTINCT ON and row_number() over
// the whole history judged every firing the triggers ever had (each joined to
// its run's display state) on every Inbox read.
var firingsSinceLastSuccessSQL = triggerEpisodeSQL("", "")

// Both the success boundary and returned rows exclude safely managed actors
// (the AttentionManagedChats predicate). Filtering after LIMIT/cutoff would let
// a managed success erase an unmanaged failure, or a long managed streak push
// it out of the episode window. An unfinished observer has no durable backstop.
// The success search filters inside its ?2 window, so it is still the newest
// ?2 unmanaged firings the episode itself can reach.
var firingsSinceLastUnmanagedSuccessSQL = triggerEpisodeSQL(unmanagedAttentionFiringSQL("s"), unmanagedAttentionFiringSQL("x"))

// everyFiringSQL is unmanagedAttentionFiringSQL's counterpart for a read that
// excludes nothing.
func everyFiringSQL(string) string { return "" }

func unmanagedAttentionFiringSQL(alias string) string {
	return ` AND NOT (` + alias + `.outcome = 'launched' AND EXISTS (
		SELECT 1 FROM attention_actors a
		JOIN chats ac ON ac.id = a.chat_id AND ac.user_id = a.user_id AND ac.project_id = a.project_id
		JOIN projects ap ON ap.id = ac.project_id AND ap.user_id = ac.user_id
		WHERE a.chat_id = ` + alias + `.chat_id AND a.user_id = ` + alias + `.user_id
		  AND (a.finished OR (a.start_seen AND a.start_state IN ('recovering', 'action_required')
		    AND EXISTS (SELECT 1 FROM attention_incidents i
		      WHERE i.user_id = a.user_id AND i.project_id = a.project_id AND i.incident_key = a.incident_key
		        AND i.state IN ('recovering', 'action_required'))))
	))`
}

func triggerEpisodeSQL(successFilter, firingFilter string) string {
	return `SELECT ` + triggerOutcomeColumns("e") + `,
	` + triggerFiringRunColumns + `
FROM (SELECT DISTINCT unnest(?1::text[]) AS id) t
LEFT JOIN LATERAL (
	SELECT w.occurred_at, w.id
	FROM (
		SELECT s.occurred_at, s.id, s.outcome, s.run_status, s.run_outcome, s.chat_id, s.user_id
		FROM trigger_events s
		WHERE s.trigger_id = t.id AND s.user_id = ?0::text` + successFilter + `
		ORDER BY s.occurred_at DESC, s.id DESC
		LIMIT ?2::integer
	) w
	WHERE w.outcome = 'launched'
		AND ((w.run_status = 'completed' AND (w.run_outcome IS NULL OR w.run_outcome NOT IN ('failure_handled', 'skipped')))
			OR (w.run_status IS NULL AND (
				SELECT sc.display_state FROM chats_with_activity sc
				WHERE sc.id = w.chat_id AND sc.user_id = w.user_id) = 5))
	ORDER BY w.occurred_at DESC, w.id DESC
	LIMIT 1
) ls ON true
CROSS JOIN LATERAL (
	SELECT ` + triggerOutcomeColumns("x") + ` FROM trigger_events x
	WHERE x.trigger_id = t.id
		AND x.user_id = ?0::text
		AND (x.occurred_at, x.id) > (COALESCE(ls.occurred_at, '-infinity'::timestamptz), COALESCE(ls.id, ''))` + firingFilter + `
	ORDER BY x.occurred_at DESC, x.id DESC
	LIMIT ?2::integer
) e
` + triggerFiringRunJoin + `
ORDER BY e.trigger_id, e.occurred_at DESC, e.id DESC`
}

// inboxEpisodeSQL is triggerEpisodeSQL for the Inbox, returning only the
// firings the Inbox's derivation can read. The same ?2-capped episode, the
// same success boundary and the same order: only the rows returned shrink.
//
// The Inbox reads an episode in three ways (handlers/inbox failingAutomations),
// and a skipped firing past the first ?3 (triggers.HealthWindow) skipped ones
// changes none of them:
//
//   - triggers.FailureStreak: a skipped firing neither extends nor ends a
//     streak (resolveFiring reads it as skipped or unresolved).
//   - the firings with a run: the attention-managed chats and the newest run
//     (LastRunChatId). A skipped firing that carries a chat is kept.
//   - triggers.ComputeHealth over the first ?3 firings, after the Inbox drops
//     its managed launched ones (unmanagedFirings). It never drops a skipped
//     firing, so one with ?3 skipped firings ahead of it is never in that
//     window, and every firing that is in it is still returned, in order.
//
// A long failure episode is mostly the skipped firings of an event trigger
// whose filter declined every event since its last success, so this cuts a
// trigger from up to ?2 rows, each decoded and probed for its run, to the
// window plus its failures and launches. Neither read shows a firing's
// definition, so that is not read either.
//
// What it returns is triggerEpisodeSQL's episode, trimmed; how it finds it is
// not. A trigger's walk used to visit every skipped firing of the episode,
// twice: in prod (2026-12-22) 3,221 firings for one user's 56 triggers, to use
// the 311 that were not skipped. So the parts that cannot need a skipped
// firing read idx_trigger_events_unskipped, which holds none (episodeFiringSQL
// is its predicate, word for word, or the planner may not use it):
//
//   - ls, the newest success. Its ?2 cap now counts only those firings. A
//     success deeper than ?2 firings of every kind leaves the newest ?2 after
//     it exactly the newest ?2, which is what finding none gives.
//   - kept, the firings after it that are returned whatever their number.
//
// The ?2 cap on the episode still counts every firing, skipped ones too:
// which failures it holds names the Inbox item (FailureStreak's First), so
// counting differently would bring back items that had aged out. capped is the
// ?2-th newest firing, searched for no further back than the oldest kept one,
// and not at all for a trigger with none.
//
// The last arm is the newest ?3 skipped firings, read only until it has them.
func inboxEpisodeSQL(successFilter, firingFilter func(alias string) string) string {
	const after = `(COALESCE(ls.occurred_at, '-infinity'::timestamptz), COALESCE(ls.id, ''))`
	return `SELECT ` + triggerEventColumnRefs("e") + `,
	` + triggerFiringRunColumns + `
FROM (SELECT DISTINCT unnest(?1::text[]) AS id) t
LEFT JOIN LATERAL (
	SELECT w.occurred_at, w.id
	FROM (
		SELECT s.occurred_at, s.id, s.outcome, s.run_status, s.run_outcome, s.chat_id, s.user_id
		FROM trigger_events s
		WHERE s.trigger_id = t.id AND s.user_id = ?0::text
			AND ` + episodeFiringSQL("s") + successFilter("s") + `
		ORDER BY s.occurred_at DESC, s.id DESC
		LIMIT ?2::integer
	) w
	WHERE w.outcome = 'launched'
		AND ((w.run_status = 'completed' AND (w.run_outcome IS NULL OR w.run_outcome NOT IN ('failure_handled', 'skipped')))
			OR (w.run_status IS NULL AND (
				SELECT sc.display_state FROM chats_with_activity sc
				WHERE sc.id = w.chat_id AND sc.user_id = w.user_id) = 5))
	ORDER BY w.occurred_at DESC, w.id DESC
	LIMIT 1
) ls ON true
CROSS JOIN LATERAL (
	WITH kept AS MATERIALIZED (
		SELECT ` + inboxEpisodeColumns("x") + ` FROM trigger_events x
		WHERE x.trigger_id = t.id AND x.user_id = ?0::text
			AND ` + episodeFiringSQL("x") + `
			AND (x.occurred_at, x.id) > ` + after + firingFilter("x") + `
		ORDER BY x.occurred_at DESC, x.id DESC
		LIMIT ?2::integer
	), capped AS (
		SELECT c.occurred_at, c.id
		FROM (SELECT k.occurred_at, k.id FROM kept k ORDER BY k.occurred_at, k.id LIMIT 1) oldest
		CROSS JOIN LATERAL (
			SELECT x.occurred_at, x.id FROM trigger_events x
			WHERE x.trigger_id = t.id AND x.user_id = ?0::text
				AND (x.occurred_at, x.id) >= (oldest.occurred_at, oldest.id)` + firingFilter("x") + `
			ORDER BY x.occurred_at DESC, x.id DESC
			OFFSET ?2::integer - 1 LIMIT 1
		) c
	)
	SELECT ` + triggerEventColumnRefs("k") + ` FROM kept k
	WHERE NOT EXISTS (SELECT 1 FROM capped c WHERE (k.occurred_at, k.id) < (c.occurred_at, c.id))
	UNION ALL
	SELECT ` + triggerEventColumnRefs("q") + ` FROM (
		SELECT ` + triggerEventColumnRefs("p") + ` FROM (
			SELECT ` + inboxEpisodeColumns("x") + ` FROM trigger_events x
			WHERE x.trigger_id = t.id AND x.user_id = ?0::text
				AND (x.occurred_at, x.id) > ` + after + firingFilter("x") + `
			ORDER BY x.occurred_at DESC, x.id DESC
			LIMIT ?2::integer
		) p
		WHERE p.outcome = 'skipped'
		ORDER BY p.occurred_at DESC, p.id DESC
		LIMIT ?3::integer
	) q
	WHERE q.chat_id IS NULL
) e
` + triggerFiringRunJoin + `
ORDER BY e.trigger_id, e.occurred_at DESC, e.id DESC`
}

// episodeFiringSQL is the predicate of idx_trigger_events_unskipped: the
// firings an episode is made of, all but the skipped ones that carry no chat.
func episodeFiringSQL(alias string) string {
	return `(` + alias + `.outcome <> 'skipped' OR ` + alias + `.chat_id IS NOT NULL)`
}

var (
	inboxEpisodesSQL         = inboxEpisodeSQL(unmanagedAttentionFiringSQL, unmanagedAttentionFiringSQL)
	inboxEpisodeFailuresSQL  = inboxEpisodeSQL(everyFiringSQL, everyFiringSQL)
	inboxEpisodeOmittedNames = map[string]bool{"definition": true}
)

// triggerEventColumnRefs is every trigger_events column of alias, by name: an
// outer query re-selecting what an inner one already projected.
func triggerEventColumnRefs(alias string) string {
	var b strings.Builder
	for i, f := range modelTables.Get(reflect.TypeFor[TriggerEvent]()).Fields {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(alias + "." + string(f.SQLName))
	}
	return b.String()
}

// inboxEpisodeColumns is triggerOutcomeColumns without the definition as
// well: the Inbox counts an episode and never shows which definition a
// firing ran.
func inboxEpisodeColumns(alias string) string {
	var b strings.Builder
	for i, f := range modelTables.Get(reflect.TypeFor[TriggerEvent]()).Fields {
		if i > 0 {
			b.WriteString(", ")
		}
		if triggerEventBodyColumns[f.Name] || inboxEpisodeOmittedNames[f.Name] {
			b.WriteString("NULL::jsonb AS " + string(f.SQLName))
			continue
		}
		b.WriteString(alias + "." + string(f.SQLName))
	}
	return b.String()
}

// InboxEpisodeSQL returns the statements of InboxEpisodes and
// InboxEpisodeFailures, with bun's ?0 (user), ?1 (trigger ids), ?2 (per
// trigger) and ?3 (window) placeholders, so a plan test runs what the Inbox does.
func InboxEpisodeSQL() (episodes, failures string) {
	return inboxEpisodesSQL, inboxEpisodeFailuresSQL
}

// InboxEpisodes is FiringsSinceLastUnmanagedSuccess as the Inbox reads it
// (inboxEpisodeSQL): the same episode, without the skipped firings past the
// first window that cannot change what the Inbox derives, and without
// definitions. window is the Inbox's health window (triggers.HealthWindow).
func InboxEpisodes(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger, window int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list the inbox's failure episodes", inboxEpisodesSQL, userID, triggerIDs, perTrigger, orm.Arg(window))
}

// InboxEpisodeFailures is FiringsSinceLastSuccess as the Inbox reads it, for
// the diagnostic failure count only (triggers.FailureStreak(…).Count), which
// no skipped firing changes: none is returned unless it carries a chat.
func InboxEpisodeFailures(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list the inbox's diagnostic failure episodes", inboxEpisodeFailuresSQL, userID, triggerIDs, perTrigger, orm.Arg(0))
}

// FiringsSinceLastUnmanagedSuccess returns the legacy inbox episode, excluding
// registered attention-managed launched chats before both the cutoff and cap.
// RecentTriggerOutcomes and FiringsSinceLastSuccess remain diagnostic reads.
func FiringsSinceLastUnmanagedSuccess(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list unmanaged firings since last success", firingsSinceLastUnmanagedSuccessSQL, userID, triggerIDs, perTrigger)
}

// FiringsSinceLastSuccess returns, per named trigger, every firing after its
// newest success (newest first, with their runs, at most perTrigger), keyed by
// trigger id. An episode is counted, never shown, and runs to hundreds of
// firings, so the events carry no body: Payload is empty, Sender and Origin
// nil (triggerOutcomeColumns).
func FiringsSinceLastSuccess(ctx context.Context, db orm.Context, userID string, triggerIDs []string, perTrigger int) (map[string][]*core.TriggerEventWithRun, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return triggerFiringsByTrigger(ctx, db, "list firings since last success", firingsSinceLastSuccessSQL, userID, triggerIDs, perTrigger)
}

// extra binds ?3 onward, for a statement that takes more than the three.
func triggerFiringsByTrigger(ctx context.Context, db orm.Context, what, query, userID string, triggerIDs []string, perTrigger int, extra ...any) (map[string][]*core.TriggerEventWithRun, error) {
	out := make(map[string][]*core.TriggerEventWithRun, len(triggerIDs))
	if len(triggerIDs) == 0 || perTrigger <= 0 {
		return out, nil
	}
	var rows []triggerFiringRow
	// Every value binds (orm.Arg; the user id binds as a string), so each
	// statement is one prepared statement and one cached plan whatever the
	// user or triggers. pgdialect.Array renders itself and stayed inline,
	// which made the text, and so the prepared statement, new for each set
	// of trigger ids: a Parse and a fresh plan on ListInbox's two slowest
	// reads (1.06s and 1.03s in prod trace ed2301a0…).
	if err := db.Bun().NewRaw(query, append([]any{userID, orm.Arg(triggerIDs), orm.Arg(perTrigger)}, extra...)...).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to %s: %w", what, err)
	}
	firings, err := triggerFiringsToCore(rows)
	if err != nil {
		return nil, err
	}
	for _, f := range firings {
		if f.Event.TriggerID == nil {
			continue
		}
		out[*f.Event.TriggerID] = append(out[*f.Event.TriggerID], f)
	}
	return out, nil
}

func triggerFiringsToCore(rows []triggerFiringRow) ([]*core.TriggerEventWithRun, error) {
	out := make([]*core.TriggerEventWithRun, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		ev, err := triggerEventToCore(&row.TriggerEvent)
		if err != nil {
			return nil, err
		}
		firing := &core.TriggerEventWithRun{Event: ev}
		if row.RunChatID != nil {
			firing.Run = &core.TriggerEventRun{
				ChatID:       *row.RunChatID,
				DisplayState: core.RunDisplayState(row.RunDisplayState),
			}
			if row.RunTitle != nil {
				firing.Run.Title = *row.RunTitle
			}
			if row.RunRootState != nil {
				firing.Run.RootStatus = core.WorkflowStatus{State: core.WorkflowState(*row.RunRootState)}
				if row.RunRootStopReason != nil {
					firing.Run.RootStatus.StopReason = core.WorkflowStopReason(*row.RunRootStopReason)
				}
			}
		}
		out = append(out, firing)
	}
	return out, nil
}

func triggerEventFromCore(ev *core.TriggerEvent) (*TriggerEvent, error) {
	payload, err := triggerJSONObject(ev.Payload)
	if err != nil {
		return nil, fmt.Errorf("marshal trigger event payload: %w", err)
	}
	// sender and origin are NULL for none.
	var sender, origin json.RawMessage
	if ev.Sender != nil {
		if sender, err = json.Marshal(ev.Sender); err != nil {
			return nil, fmt.Errorf("marshal trigger event sender: %w", err)
		}
	}
	if ev.Origin != nil {
		if origin, err = json.Marshal(ev.Origin); err != nil {
			return nil, fmt.Errorf("marshal trigger event origin: %w", err)
		}
	}
	definition, err := triggerEventDefinitionJSON(ev.Definition)
	if err != nil {
		return nil, err
	}
	return &TriggerEvent{
		ID:                ev.ID,
		TriggerID:         ev.TriggerID,
		UserID:            ev.UserID,
		Kind:              ev.Kind,
		DedupeKey:         ev.DedupeKey,
		OccurredAt:        ev.OccurredAt,
		Payload:           payload,
		Outcome:           ev.Outcome,
		OutcomeDetail:     ev.OutcomeDetail,
		ChatID:            ev.ChatID,
		CreatedAt:         ev.CreatedAt,
		Sender:            sender,
		Origin:            origin,
		Definition:        definition,
		PlacementPriority: ev.PlacementPriority,

		PlacementMinFreeDisk: placementBytes(ev.PlacementDisk, func(d core.PlacementDisk) uint64 { return d.MinFreeBytes }),
		PlacementDiskPerRun:  placementBytes(ev.PlacementDisk, func(d core.PlacementDisk) uint64 { return d.PerRunBytes }),
	}, nil
}

// triggerEventDefinitionJSON is a firing's definition as stored: NULL for none.
func triggerEventDefinitionJSON(def *core.TriggerEventDefinition) (json.RawMessage, error) {
	if def == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(def)
	if err != nil {
		return nil, fmt.Errorf("marshal trigger event definition: %w", err)
	}
	return encoded, nil
}

func triggerEventToCore(row *TriggerEvent) (*core.TriggerEvent, error) {
	payload := map[string]any{}
	if err := triggerJSONInto(row.Payload, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal trigger event payload (event %s): %w", row.ID, err)
	}
	var sender *core.TriggerSender
	if len(row.Sender) > 0 {
		sender = &core.TriggerSender{}
		if err := json.Unmarshal(row.Sender, sender); err != nil {
			return nil, fmt.Errorf("unmarshal trigger event sender (event %s): %w", row.ID, err)
		}
	}
	var origin *core.TriggerOrigin
	if len(row.Origin) > 0 {
		origin = &core.TriggerOrigin{}
		if err := json.Unmarshal(row.Origin, origin); err != nil {
			return nil, fmt.Errorf("unmarshal trigger event origin (event %s): %w", row.ID, err)
		}
	}
	var definition *core.TriggerEventDefinition
	if len(row.Definition) > 0 {
		definition = &core.TriggerEventDefinition{}
		if err := json.Unmarshal(row.Definition, definition); err != nil {
			return nil, fmt.Errorf("unmarshal trigger event definition (event %s): %w", row.ID, err)
		}
	}
	ev := &core.TriggerEvent{
		ID:                  row.ID,
		TriggerID:           row.TriggerID,
		UserID:              row.UserID,
		Kind:                row.Kind,
		DedupeKey:           row.DedupeKey,
		OccurredAt:          row.OccurredAt,
		Payload:             payload,
		Outcome:             row.Outcome,
		OutcomeDetail:       row.OutcomeDetail,
		ChatID:              row.ChatID,
		CreatedAt:           row.CreatedAt,
		Sender:              sender,
		Origin:              origin,
		Definition:          definition,
		CapacityOrder:       row.CapacityOrder,
		CapacityProjectID:   row.CapacityProjectID,
		CapacityWorkflowRef: row.CapacityWorkflowRef,
		CapacityKey:         row.CapacityKey,
		CapacityRunningKey:  row.CapacityRunningKey,
		CapacityPriority:    row.CapacityPriority,
		PlacementPriority:   row.PlacementPriority,
		PlacementDisk:       placementDiskOf(row.PlacementMinFreeDisk, row.PlacementDiskPerRun),
	}
	if row.RunStatus != nil {
		ev.RunStatus = *row.RunStatus
	}
	if row.RunOutcome != nil {
		ev.RunOutcome = *row.RunOutcome
	}
	return ev, nil
}

// priorTriggerFailuresSQL is, for each (trigger, since, before) triple, the
// time of the trigger's newest FAILED firing in [since, before) after its
// latest success before before: ?1 the trigger ids, ?2 and ?3 the bounds,
// in the same order, ?0 the user. A
// failed firing is one that could not launch, or one whose run failed or
// completed only because its failure path ran (resolveRecordedRun's rule); a
// skipped run, or one still going, is not. ord is the triple's 1-based
// position, so the same trigger may be asked about at several bounds.
//
// Each lateral walks idx_trigger_events_trigger_occurred_id newest first
// within the window. A success before since cannot separate any candidate
// failure from before, so the success search need not read older history.
const priorTriggerFailuresSQL = `SELECT t.ord::integer AS ord, f.occurred_at
FROM unnest(?1::text[], ?2::timestamptz[], ?3::timestamptz[]) WITH ORDINALITY AS t(id, since, before, ord)
LEFT JOIN LATERAL (
	SELECT s.occurred_at, s.id FROM trigger_events s
	WHERE s.trigger_id = t.id AND s.user_id = ?0::text
		AND s.occurred_at >= t.since AND s.occurred_at < t.before
		AND s.outcome = 'launched'
		AND ((s.run_status = 'completed' AND (s.run_outcome IS NULL OR s.run_outcome NOT IN ('failure_handled', 'skipped')))
			OR (s.run_status IS NULL AND (
				SELECT sc.display_state FROM chats_with_activity sc
				WHERE sc.id = s.chat_id AND sc.user_id = s.user_id) = 5))
	ORDER BY s.occurred_at DESC, s.id DESC
	LIMIT 1
) ls ON true
CROSS JOIN LATERAL (
	SELECT x.occurred_at FROM trigger_events x
	WHERE x.trigger_id = t.id AND x.user_id = ?0::text
		AND x.occurred_at >= t.since AND x.occurred_at < t.before
		AND (x.occurred_at, x.id) > (COALESCE(ls.occurred_at, '-infinity'::timestamptz), COALESCE(ls.id, ''))
		AND (x.outcome = 'failed'
			OR (x.outcome = 'launched' AND (x.run_status = 'failed' OR x.run_outcome = 'failure_handled')))
	ORDER BY x.occurred_at DESC, x.id DESC
	LIMIT 1
) f`

// PriorTriggerFailuresSQL returns PriorTriggerFailures' statement, with bun's
// ?0..?3 placeholders, so a plan test runs the exact statement the Inbox does.
func PriorTriggerFailuresSQL() string { return priorTriggerFailuresSQL }

// PriorTriggerFailures returns, for each triggerIDs[i], when its newest failed
// firing in the window before before[i] occurred: in [before[i]-window,
// before[i]) and after its latest success, nil when it had none. The result
// is aligned with triggerIDs; a trigger may be named more than once, at
// different bounds. It is what tells a new streak after recovery or a quiet
// spell from one more failure of an
// automation that keeps failing (triggers.Habitual).
func PriorTriggerFailures(ctx context.Context, db orm.Context, userID string, triggerIDs []string, before []time.Time, window time.Duration) ([]*time.Time, error) {
	if userID == "" {
		return nil, errors.New("user ID cannot be empty")
	}
	if len(triggerIDs) != len(before) {
		return nil, fmt.Errorf("prior trigger failures: %d trigger ids, %d bounds", len(triggerIDs), len(before))
	}
	out := make([]*time.Time, len(triggerIDs))
	if len(triggerIDs) == 0 {
		return out, nil
	}
	since := make([]time.Time, len(before))
	for i, b := range before {
		since[i] = b.Add(-window)
	}
	var rows []struct {
		Ord        int       `bun:"ord"`
		OccurredAt time.Time `bun:"occurred_at"`
	}
	// Every value binds (orm.Arg), as in triggerFiringsByTrigger: one
	// prepared statement whatever the user, triggers or bounds.
	if err := db.Bun().NewRaw(priorTriggerFailuresSQL, userID, orm.Arg(triggerIDs), orm.Arg(since), orm.Arg(before)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list prior trigger failures: %w", err)
	}
	for _, r := range rows {
		if r.Ord < 1 || r.Ord > len(out) {
			continue
		}
		at := r.OccurredAt
		out[r.Ord-1] = &at
	}
	return out, nil
}

// TriggerEventExtra carries fields on TriggerEvent that are NOT columns — computed
// values, transient state, anything derived rather than stored. TriggerEvent is
// embedded on TriggerEventExtra (see trigger_event_orm.go), so a field added here is a field on
// every TriggerEvent value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type TriggerEventExtra struct {
}
