// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for TriggerRegistration. The generated trigger_registration_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: triggerRegistrationRepo (a *crud.Repo[TriggerRegistration]) and the
//     package-level GetTriggerRegistrationByID / ListTriggerRegistration / CreateTriggerRegistration / UpdateTriggerRegistration / DeleteTriggerRegistration
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     TriggerRegistration struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindTriggerRegistrationBy(ctx context.Context, db orm.Context, /* args */) ([]*TriggerRegistration, error) {
//		var rows []*TriggerRegistration
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("provider = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveTriggerRegistrations(ctx context.Context, db orm.Context) ([]*TriggerRegistration, error) {
//		return ListTriggerRegistration(ctx, db, orm.WhereEq("provider", true))
//	}
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// GetTriggerRegistration returns a trigger's provider state, or
// core.ErrTriggerRegistrationNotFound.
func GetTriggerRegistration(ctx context.Context, db orm.Context, triggerID string) (*core.TriggerRegistration, error) {
	row, err := GetTriggerRegistrationByID(ctx, db, triggerID)
	if errors.Is(err, svcerr.ErrNotFound) {
		return nil, core.ErrTriggerRegistrationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get trigger registration: %w", err)
	}
	return triggerRegistrationToCore(row), nil
}

// ListTriggerRegistrationsForUser returns the named triggers' registrations,
// keyed by trigger id, in ONE query, for health. Joined through triggers so
// only the caller's own appear.
func ListTriggerRegistrationsForUser(ctx context.Context, db orm.Context, userID string, triggerIDs []string) (map[string]*core.TriggerRegistration, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	out := map[string]*core.TriggerRegistration{}
	if len(triggerIDs) == 0 {
		return out, nil
	}
	var rows []*TriggerRegistration
	err := db.Bun().NewSelect().Model(&rows).
		Join("JOIN triggers AS t ON t.id = trigger_registrations.trigger_id").
		Where("t.user_id = ?", userID).
		Where("trigger_registrations.trigger_id IN (?)", bun.List(triggerIDs)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list trigger registrations: %w", err)
	}
	for _, row := range rows {
		out[row.TriggerID] = triggerRegistrationToCore(row)
	}
	return out, nil
}

// upsertTriggerRegistrationSQL writes a trigger's provider state. status_since
// moves only when status changes, so it is the start of the current status
// episode however often the source is polled.
const upsertTriggerRegistrationSQL = `INSERT INTO trigger_registrations (
	trigger_id, provider, registration_id, cursor, last_polled_at, status, status_detail,
	last_gap_at, last_gap_detail, status_since, created_at, updated_at
) VALUES (
	?0, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, NOW(), NOW(), NOW()
)
ON CONFLICT (trigger_id) DO UPDATE SET
	provider = EXCLUDED.provider,
	registration_id = EXCLUDED.registration_id,
	cursor = EXCLUDED.cursor,
	last_polled_at = EXCLUDED.last_polled_at,
	status_since = CASE WHEN trigger_registrations.status = EXCLUDED.status
	                    THEN trigger_registrations.status_since ELSE NOW() END,
	status = EXCLUDED.status,
	status_detail = EXCLUDED.status_detail,
	last_gap_at = EXCLUDED.last_gap_at,
	last_gap_detail = EXCLUDED.last_gap_detail,
	updated_at = NOW()`

// UpsertTriggerRegistration records a trigger's provider state. An empty
// Status is core.TriggerRegistrationActive.
func UpsertTriggerRegistration(ctx context.Context, db orm.Context, reg *core.TriggerRegistration) error {
	if reg == nil || reg.TriggerID == "" {
		return errors.New("trigger registration needs a trigger ID")
	}
	status := reg.Status
	if status == "" {
		status = core.TriggerRegistrationActive
	}
	_, err := db.Bun().NewRaw(upsertTriggerRegistrationSQL,
		reg.TriggerID, reg.Provider, reg.RegistrationID, reg.Cursor, reg.LastPolledAt, status,
		reg.StatusDetail, reg.LastGapAt, reg.LastGapDetail).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to upsert trigger registration: %w", err)
	}
	return nil
}

// AlertConnectionClock is the database's time. Attempts to connect an alerting
// webhook are ordered by it, because they run on several machines.
func AlertConnectionClock(ctx context.Context, db orm.Context) (time.Time, error) {
	var now time.Time
	if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("failed to read the database clock: %w", err)
	}
	return now, nil
}

// recordAlertConnectionSQL writes one attempt's result. It is skipped when the
// trigger is not an enabled alerting webhook any more, and when a newer attempt
// is recorded. A registration left by another provider (the trigger was polled
// before) is replaced whole.
const recordAlertConnectionSQL = `WITH prev AS (
	SELECT status, status_since, updated_at FROM trigger_registrations
	WHERE trigger_id = ?0 AND provider = ?1
), written AS (
	INSERT INTO trigger_registrations AS r (
		trigger_id, provider, last_polled_at, status, status_detail, status_since, created_at, updated_at
	)
	SELECT t.id, ?1::text, ?2::timestamptz, ?3::text, ?4::text, NOW(), NOW(), NOW() FROM triggers t
	WHERE t.id = ?0 AND t.enabled AND t.kind = ?5 AND t.config->>'source' = ?6
	ON CONFLICT (trigger_id) DO UPDATE SET
		provider = EXCLUDED.provider,
		registration_id = '',
		cursor = '',
		last_polled_at = EXCLUDED.last_polled_at,
		status_since = CASE WHEN r.provider = EXCLUDED.provider AND r.status = EXCLUDED.status
		                    THEN r.status_since ELSE NOW() END,
		status = EXCLUDED.status,
		status_detail = EXCLUDED.status_detail,
		last_gap_at = NULL,
		last_gap_detail = '',
		updated_at = NOW()
	WHERE r.provider <> EXCLUDED.provider OR r.last_polled_at IS NULL OR r.last_polled_at <= EXCLUDED.last_polled_at
	RETURNING status, status_since, updated_at
)
SELECT written.status AS status, written.status_since AS since, written.updated_at AS at,
	prev.status AS prev_status, prev.status_since AS prev_since, prev.updated_at AS prev_at
FROM written LEFT JOIN prev ON TRUE`

// RecordAlertConnection records the attempt to connect a trigger to its
// organization's alerts that began at started (AlertConnectionClock). failure
// is the sentence its owner reads, "" when it connected.
func RecordAlertConnection(ctx context.Context, db orm.Context, triggerID string, started time.Time, failure string) (core.AlertConnectionWrite, error) {
	status := core.TriggerRegistrationActive
	if failure != "" {
		status = core.TriggerRegistrationError
	}
	var rows []struct {
		Status     string     `bun:"status"`
		Since      time.Time  `bun:"since"`
		At         time.Time  `bun:"at"`
		PrevStatus *string    `bun:"prev_status"`
		PrevSince  *time.Time `bun:"prev_since"`
		PrevAt     *time.Time `bun:"prev_at"`
	}
	err := db.Bun().NewRaw(recordAlertConnectionSQL, triggerID, core.TriggerProviderAlerts, started, status, failure,
		core.TriggerKindWebhook, core.WebhookSourceAlerting).Scan(ctx, &rows)
	if err != nil {
		return core.AlertConnectionWrite{}, fmt.Errorf("failed to record an alert connection: %w", err)
	}
	if len(rows) == 0 {
		return core.AlertConnectionWrite{}, nil
	}
	row := rows[0]
	out := core.AlertConnectionWrite{After: &core.AlertConnectionState{Status: row.Status, Since: row.Since, At: row.At}}
	if row.PrevStatus != nil && row.PrevSince != nil && row.PrevAt != nil {
		out.Before = &core.AlertConnectionState{Status: *row.PrevStatus, Since: *row.PrevSince, At: *row.PrevAt}
	}
	return out, nil
}

// ForgetAlertConnections deletes the recorded connections of triggers that are
// off or no longer alerting webhooks, so one turned on again starts afresh.
func ForgetAlertConnections(ctx context.Context, db orm.Context) error {
	_, err := db.Bun().NewRaw(`DELETE FROM trigger_registrations AS r USING triggers AS t
WHERE t.id = r.trigger_id AND r.provider = ?0
	AND NOT (t.enabled AND t.kind = ?1 AND COALESCE(t.config->>'source', '') = ?2)`,
		core.TriggerProviderAlerts, core.TriggerKindWebhook, core.WebhookSourceAlerting).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to forget alert connections: %w", err)
	}
	return nil
}

// ListFailedAlertConnections is the ids of the triggers whose last recorded
// attempt to connect to their organization's alerts failed.
func ListFailedAlertConnections(ctx context.Context, db orm.Context) ([]string, error) {
	var ids []string
	err := db.Bun().NewSelect().Model((*TriggerRegistration)(nil)).Column("trigger_id").
		Where("provider = ?", core.TriggerProviderAlerts).
		Where("status = ?", core.TriggerRegistrationError).
		Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("failed to list failed alert connections: %w", err)
	}
	return ids, nil
}

func triggerRegistrationToCore(row *TriggerRegistration) *core.TriggerRegistration {
	return &core.TriggerRegistration{
		TriggerID:      row.TriggerID,
		Provider:       row.Provider,
		RegistrationID: row.RegistrationID,
		Cursor:         row.Cursor,
		LastPolledAt:   row.LastPolledAt,
		Status:         row.Status,
		StatusDetail:   row.StatusDetail,
		StatusSince:    row.StatusSince,
		LastGapAt:      row.LastGapAt,
		LastGapDetail:  row.LastGapDetail,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

// TriggerRegistrationExtra carries fields on TriggerRegistration that are NOT columns — computed
// values, transient state, anything derived rather than stored. TriggerRegistration is
// embedded on TriggerRegistrationExtra (see trigger_registration_orm.go), so a field added here is a field on
// every TriggerRegistration value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type TriggerRegistrationExtra struct {
}
