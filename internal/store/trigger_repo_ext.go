// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Trigger. The generated trigger_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: triggerRepo (a *crud.Repo[Trigger]) and the
//     package-level GetTriggerByID / ListTrigger / CreateTrigger / UpdateTrigger / DeleteTrigger
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Trigger struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindTriggerBy(ctx context.Context, db orm.Context, /* args */) ([]*Trigger, error) {
//		var rows []*Trigger
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("user_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveTriggers(ctx context.Context, db orm.Context) ([]*Trigger, error) {
//		return ListTrigger(ctx, db, orm.WhereEq("user_id", true))
//	}
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/reliant-labs/forge/pkg/crud"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// InsertTrigger stores a new trigger definition. The caller's CreatedAt and
// UpdatedAt are the row's (Create stamps only a timestamp left unset).
func InsertTrigger(ctx context.Context, db orm.Context, t *core.Trigger) error {
	row, err := triggerFromCore(t)
	if err != nil {
		return err
	}
	// A trigger in a project scheduled for deletion is refused
	// (project_schedule.go).
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if t.WorkflowTrigger != nil {
			if err := lockActivationSlot(ctx, db, t, *t.WorkflowTrigger); err != nil {
				return err
			}
		}
		return projectDeletedError(CreateTrigger(ctx, db, row))
	})
}

// activationWorkflowKey matches the workflow identity used by EnableWorkflow.
func activationWorkflowKey(ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "builtin://") {
		return strings.ToLower(ref)
	}
	return workflowref.ProjectSlug(ref)
}

// lockActivationSlot serializes adoption with explicit creation and editing.
// Explicit actions may share a declaration; only adoption checks for a collision.
func lockActivationSlot(ctx context.Context, db orm.Context, t *core.Trigger, name string) error {
	key, err := json.Marshal([]string{"activation-slot", t.UserID, t.ProjectID, activationWorkflowKey(t.Workflow), name})
	if err != nil {
		return err
	}
	_, err = db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, string(key)).Exec(ctx)
	return err
}

// activationSlotFree must be called after locking, in READ COMMITTED, so its
// existence check sees a competing writer's commit after waiting for the lock.
func activationSlotFree(ctx context.Context, db orm.Context, t *core.Trigger, name string) (bool, error) {
	rows, err := ListTrigger(ctx, db, orm.WhereEq(TriggerFieldUserID, t.UserID),
		orm.WhereEq(TriggerFieldProjectID, t.ProjectID), orm.WhereEq(TriggerFieldWorkflowTrigger, name))
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.ID != t.ID && activationWorkflowKey(row.Workflow) == activationWorkflowKey(t.Workflow) {
			return false, nil
		}
	}
	return true, nil
}

// namedTrigger is a triggers row with the display names its reads join in.
type namedTrigger struct {
	Trigger
	ProjectName  string `bun:"project_name"`
	DaemonName   string `bun:"daemon_name"`
	MachineState string `bun:"machine_state"`
	PoolName     string `bun:"machine_pool_name"`
}

func (n *namedTrigger) toCore() (*core.Trigger, error) {
	t, err := triggerToCore(&n.Trigger)
	if err != nil {
		return nil, err
	}
	t.ProjectName, t.DaemonName, t.MachineState = n.ProjectName, n.DaemonName, n.MachineState
	t.MachinePoolName = n.PoolName
	return t, nil
}

// namedTriggerSQL joins the display names so a trigger can be shown without a
// second lookup. LEFT JOINs: a daemon id is not a foreign key, and an absent
// name must not hide the trigger. GetTrigger and ListTriggersForUser add
// their WHERE and ORDER BY.
var namedTriggerSQL = `SELECT ` + columnsOf[Trigger]("t") + `,
	COALESCE(p.name, '')::text AS project_name,
	COALESCE(NULLIF(d.name, ''), d.hostname, '')::text AS daemon_name,
	COALESCE(mp.name, '')::text AS machine_pool_name,
	CASE WHEN t.no_machine THEN 'none'
	     WHEN t.machine_pool_id IS NOT NULL THEN 'pool'
	     WHEN d.id IS NULL THEN 'removed'
	     WHEN EXISTS (SELECT 1 FROM daemon_attachment a WHERE a.daemon_id = d.id
	       AND a.user_id = t.user_id AND a.last_stream_activity > now() - interval '90 seconds') THEN 'connected'
	     WHEN d.lifecycle_phase IN ('provisioning', 'cloning') THEN 'starting'
	     WHEN d.lifecycle_phase IN ('suspending', 'suspended') THEN 'suspended'
	     WHEN d.lifecycle_phase = 'failed' THEN 'failed'
	     ELSE 'disconnected' END::text AS machine_state
FROM triggers t
LEFT JOIN projects p ON p.id = t.project_id
LEFT JOIN daemons d ON d.id = t.daemon_id AND d.user_id = t.user_id
LEFT JOIN machine_pools mp ON mp.id = t.machine_pool_id
`

// GetTrigger returns the trigger with its project and daemon display names,
// or core.ErrTriggerNotFound.
func GetTrigger(ctx context.Context, db orm.Context, id string) (*core.Trigger, error) {
	if id == "" {
		return nil, fmt.Errorf("trigger ID cannot be empty")
	}
	var row namedTrigger
	if err := db.Bun().NewRaw(namedTriggerSQL+`WHERE t.id = ?0`, id).Scan(ctx, &row); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, core.ErrTriggerNotFound
		}
		return nil, fmt.Errorf("failed to get trigger: %w", err)
	}
	return row.toCore()
}

// ListTriggersForUser lists one user's triggers, newest first, with their
// display names; f.ProjectID narrows to one project. It is always scoped to
// one user: the unscoped listing is ListAllTriggers, a separate query so "no
// user" can never be reached by passing an empty string.
func ListTriggersForUser(ctx context.Context, db orm.Context, f core.TriggerFilters) ([]*core.Trigger, error) {
	if f.UserID == "" {
		return nil, fmt.Errorf("user ID cannot be empty; use ListAllTriggers to list every user's triggers")
	}
	var rows []namedTrigger
	// ?2 is the org a list names (NULL: no org filter); ?3 also lists the
	// triggers with no org yet (the caller's default org, core.OrgScope).
	var orgID *string
	unassigned := false
	if f.Org != nil {
		orgID, unassigned = &f.Org.OrgID, f.Org.IncludeUnassigned
	}
	err := db.Bun().NewRaw(namedTriggerSQL+`WHERE t.user_id = ?0
	AND (?1::text IS NULL OR t.project_id = ?1::text)
	AND (?2::text IS NULL OR t.org_id = ?2::text OR (?3 AND t.org_id IS NULL))
ORDER BY t.created_at DESC, t.id`, f.UserID, f.ProjectID, orgID, unassigned).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list triggers: %w", err)
	}
	out := make([]*core.Trigger, 0, len(rows))
	for i := range rows {
		t, err := rows[i].toCore()
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// ListAllTriggers lists every user's triggers, newest first. Only the
// schedule syncer's reconciliation calls it.
func ListAllTriggers(ctx context.Context, db orm.Context) ([]*core.Trigger, error) {
	rows, err := ListTrigger(ctx, db,
		orm.WithOrderBy(TriggerFieldCreatedAt, orm.Desc),
		orm.WithOrderBy(TriggerFieldID, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list all triggers: %w", err)
	}
	return triggersToCore(rows)
}

// LockTrigger row-locks the trigger for the rest of the surrounding
// transaction, serializing the overlap check with the launch it guards across
// concurrent fires. A missing trigger is core.ErrTriggerNotFound.
func LockTrigger(ctx context.Context, db orm.Context, id string) error {
	if id == "" {
		return errors.New("trigger ID cannot be empty")
	}
	var locked string
	if err := db.Bun().NewRaw(`SELECT id FROM triggers WHERE id = ?0 FOR UPDATE`, id).Scan(ctx, &locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrTriggerNotFound
		}
		return fmt.Errorf("failed to lock trigger: %w", err)
	}
	return nil
}

// triggerDefinitionColumns are what ReplaceTrigger writes; updated_at is
// stamped with them. Identity columns (id, user_id, kind) are not updatable:
// changing the owner would silently re-point which identity the run executes
// as, and changing the kind would leave Config describing a source that no
// longer applies. The webhook credentials have their own write paths, so no
// definition update can touch them.
var triggerDefinitionColumns = []string{
	TriggerFieldProjectID, TriggerFieldWorktreeID, TriggerFieldName, TriggerFieldEnabled,
	TriggerFieldWorkflow, TriggerFieldPresets, TriggerFieldParams, TriggerFieldMessage,
	TriggerFieldConfig, TriggerFieldDaemonID, TriggerFieldNotifyOnComplete,
	TriggerFieldFilter, TriggerFieldConnectionID, TriggerFieldWorkflowTrigger, TriggerFieldNoMachine,
	TriggerFieldMachinePoolID, TriggerFieldActingIdentity, TriggerFieldPlacementPriority,
	TriggerFieldConcurrencyMaxRunning, TriggerFieldConcurrencyMaxRunningPerKey, TriggerFieldConcurrencyPerMember,
	TriggerFieldOwnSchedule,
}

// ReplaceTrigger rewrites a trigger's definition and stamps updated_at, or
// returns core.ErrTriggerNotFound. A trigger's org is fixed, so it is not a
// definition column: t.OrgID only fills one the trigger does not have yet
// (an update that moved it decided its org, see the trigger handler). It
// writes an org, so its caller holds the owner's org lock (LockUserOrgs).
func ReplaceTrigger(ctx context.Context, db orm.Context, t *core.Trigger) error {
	row, err := triggerFromCore(t)
	if err != nil {
		return err
	}
	columns := triggerDefinitionColumns
	if t.Enabled {
		// Enabling a trigger the system paused clears why it was paused; a
		// definition that stays disabled keeps the reason it has.
		columns = append(append([]string(nil), columns...), TriggerFieldPausedReason)
	}
	if t.UnattendedFunding != "" {
		// Written only when the caller decided it: a write back that never
		// read the stamp must not clear it (NULL reads as any, a loosening).
		columns = append(append([]string(nil), columns...), TriggerFieldUnattendedFunding)
	}
	if err := writeTrigger(ctx, db, row, "definition", columns...); err != nil {
		return err
	}
	if t.OrgID == nil {
		return nil
	}
	if _, err := db.Bun().NewRaw(`UPDATE triggers SET org_id = ? WHERE id = ? AND org_id IS NULL`, *t.OrgID, t.ID).Exec(ctx); err != nil {
		return fmt.Errorf("stamp the trigger's org: %w", err)
	}
	return nil
}

// RemoveTrigger deletes a trigger. Deleting one that does not exist is not an
// error.
func RemoveTrigger(ctx context.Context, db orm.Context, id string) error {
	if id == "" {
		return fmt.Errorf("trigger ID cannot be empty")
	}
	if err := DeleteTrigger(ctx, db, id); err != nil && !errors.Is(err, svcerr.ErrNotFound) {
		return err
	}
	return nil
}

// SetTriggerEnabled turns a trigger on or off, or returns
// core.ErrTriggerNotFound. Either way it clears paused_reason: a person
// pausing or resuming it is the reason now.
func SetTriggerEnabled(ctx context.Context, db orm.Context, id string, enabled bool) error {
	return writeTrigger(ctx, db, &Trigger{ID: id, Enabled: &enabled}, "enabled", TriggerFieldEnabled, TriggerFieldPausedReason)
}

// PauseTrigger turns a trigger off with the reason the system paused it
// (core.TriggerPaused*), or returns core.ErrTriggerNotFound.
func PauseTrigger(ctx context.Context, db orm.Context, id, reason string) error {
	enabled := false
	now := time.Now().UTC()
	// A new pause owes its notice now: the previous pause's sweep claim
	// (pause_notice_next_at) is not this one's.
	return writeTrigger(ctx, db, &Trigger{ID: id, Enabled: &enabled, PausedReason: &reason, PausedAt: &now}, "paused",
		TriggerFieldEnabled, TriggerFieldPausedReason, TriggerFieldPausedAt, TriggerFieldPauseNoticeNextAt)
}

// SetTriggerWebhookTokenHash rotates a webhook trigger's token hash. The hash
// has its own write path: no definition update can touch it, and rotating it
// is one statement. It clears any pending and previous token: the token it
// stores is the trigger's only one. A missing trigger is core.ErrTriggerNotFound.
func SetTriggerWebhookTokenHash(ctx context.Context, db orm.Context, id string, hash []byte) error {
	if id == "" {
		return fmt.Errorf("trigger ID cannot be empty")
	}
	return writeTrigger(ctx, db, &Trigger{ID: id, WebhookTokenHash: hash}, "webhook token",
		append([]string{TriggerFieldWebhookTokenHash, TriggerFieldWebhookTokenPendingHash, TriggerFieldWebhookTokenPendingSealed,
			TriggerFieldWebhookTokenPendingKeepsPrevious}, triggerPreviousTokenColumns...)...)
}

// triggerPreviousTokenColumns hold the token an alerting webhook's sender may
// still use for WebhookPreviousTokenGrace after it was renewed.
var triggerPreviousTokenColumns = []string{TriggerFieldWebhookTokenPreviousHash, TriggerFieldWebhookTokenPreviousUntil}

// WebhookPreviousTokenGrace is how long a renewed token's predecessor still
// opens the trigger. The sender takes up a new token within about two minutes
// (the control plane's sync and the file reaching Alertmanager), and tries a
// refused alert again only after five. The receiver compares it with its own
// clock, so it is under the five minutes it must never exceed.
const WebhookPreviousTokenGrace = 4 * time.Minute

// StageTriggerWebhookPendingToken stores a token about to be handed to its
// sender (the control plane, for a `source: alerting` webhook) before that
// sender holds it: its hash, which the receiver accepts beside the current
// token, and the token sealed by the caller, so a retry can hand over the
// same one. It stages only on a trigger with no pending token, and reports
// false (writing nothing) when one is already pending: the caller hands that
// one over instead, so the sender never holds a token neither stored hash
// accepts. A missing trigger is core.ErrTriggerNotFound.
//
// keepPrevious is whether promoting the token leaves the current one working
// for WebhookPreviousTokenGrace. It is stored with the pending token, because
// another provision may promote it. false also holds for a token already
// pending, and ends a previous token now; true never changes one staged with
// false. Nor does it keep the current token once a project move has said that
// it ends with the next one (moveProjectOrgTriggerSQL), which promoting that
// one settles.
func StageTriggerWebhookPendingToken(ctx context.Context, db orm.Context, id string, hash, sealed []byte, keepPrevious bool) (bool, error) {
	if id == "" {
		return false, errors.New("trigger ID cannot be empty")
	}
	if !keepPrevious {
		if _, err := db.Bun().NewUpdate().Model((*Trigger)(nil)).
			Set("webhook_token_pending_keeps_previous = FALSE").
			Set("webhook_token_previous_hash = NULL").
			Set("webhook_token_previous_until = NULL").
			Where("id = ?", id).
			Exec(ctx); err != nil {
			return false, fmt.Errorf("failed to end the previous webhook token: %w", err)
		}
	}
	res, err := db.Bun().NewUpdate().Model((*Trigger)(nil)).
		Set("webhook_token_pending_hash = ?", hash).
		Set("webhook_token_pending_sealed = ?", sealed).
		Set("webhook_token_pending_keeps_previous = ? AND COALESCE(webhook_token_pending_keeps_previous, TRUE)", keepPrevious).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Where("webhook_token_pending_hash IS NULL").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to stage pending webhook token: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return n > 0, err
	}
	if _, err := GetTriggerByID(ctx, db, id); errors.Is(err, svcerr.ErrNotFound) {
		return false, core.ErrTriggerNotFound
	} else if err != nil {
		return false, fmt.Errorf("failed to stage pending webhook token: %w", err)
	}
	return false, nil
}

// PromoteTriggerWebhookPendingToken makes the pending token whose hash is
// hash the trigger's token and clears the pending one. It is a no-op when
// hash is no longer the pending one (another provision promoted it, or an
// adoption cleared it): promoting is never a reason to drop a token staged
// after it. A missing trigger is a no-op too. The token it replaces stays as
// the previous one for WebhookPreviousTokenGrace when the pending one was
// staged to keep it and the trigger is on; otherwise it ends here, with any
// previous one.
func PromoteTriggerWebhookPendingToken(ctx context.Context, db orm.Context, id string, hash []byte) error {
	if id == "" {
		return errors.New("trigger ID cannot be empty")
	}
	_, err := db.Bun().NewUpdate().Model((*Trigger)(nil)).
		Set("webhook_token_hash = webhook_token_pending_hash").
		Set("webhook_token_pending_hash = NULL").
		Set("webhook_token_pending_sealed = NULL").
		Set("webhook_token_pending_keeps_previous = NULL").
		Set("webhook_token_previous_hash = CASE WHEN webhook_token_pending_keeps_previous AND enabled THEN webhook_token_hash END").
		Set("webhook_token_previous_until = CASE WHEN webhook_token_pending_keeps_previous AND enabled AND webhook_token_hash IS NOT NULL THEN NOW() + make_interval(secs => ?) END",
			WebhookPreviousTokenGrace.Seconds()).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Where("webhook_token_pending_hash = ?", hash).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to promote pending webhook token: %w", err)
	}
	return nil
}

// SetTriggerWebhookSecret stores the HMAC secret, sealed by the caller under
// the owner's tenant; nil clears it. A missing trigger is
// core.ErrTriggerNotFound.
func SetTriggerWebhookSecret(ctx context.Context, db orm.Context, id string, sealed []byte) error {
	if id == "" {
		return errors.New("trigger ID cannot be empty")
	}
	return writeTrigger(ctx, db, &Trigger{ID: id, WebhookSecretSealed: sealed}, "webhook secret", TriggerFieldWebhookSecretSealed)
}

// writeTrigger writes the named columns of a trigger and stamps updated_at.
//
// One that turns the trigger off ends its previous webhook token with it, so
// turning it on again does not bring that back.
func writeTrigger(ctx context.Context, db orm.Context, row *Trigger, what string, fields ...string) error {
	if slices.Contains(fields, TriggerFieldEnabled) && (row.Enabled == nil || !*row.Enabled) {
		fields = append(slices.Clone(fields), triggerPreviousTokenColumns...)
	}
	err := projectDeletedError(UpdateTriggerMasked(ctx, db, row, fields, crud.NoReadBack()))
	if errors.Is(err, core.ErrProjectScheduledForDeletion) {
		return err
	}
	if errors.Is(err, svcerr.ErrNotFound) {
		return core.ErrTriggerNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to update trigger %s: %w", what, err)
	}
	return nil
}

// GetTriggerWebhookCredentials returns a webhook trigger's token hash and
// sealed secret, or core.ErrTriggerNotFound. Only the webhook receiver reads
// these; they are never rendered.
func GetTriggerWebhookCredentials(ctx context.Context, db orm.Context, id string) (*core.TriggerWebhookCredentials, error) {
	if id == "" {
		return nil, core.ErrTriggerNotFound
	}
	row, err := GetTriggerByID(ctx, db, id)
	if errors.Is(err, svcerr.ErrNotFound) {
		return nil, core.ErrTriggerNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get webhook credentials: %w", err)
	}
	return &core.TriggerWebhookCredentials{TokenHash: row.WebhookTokenHash, PendingTokenHash: row.WebhookTokenPendingHash,
		PendingTokenSealed: row.WebhookTokenPendingSealed, PreviousTokenHash: row.WebhookTokenPreviousHash,
		PreviousTokenUntil: row.WebhookTokenPreviousUntil, SecretSealed: row.WebhookSecretSealed}, nil
}

// SetTriggerProjection refreshes an activation's projection of its workflow's
// declaration: the config and filter routing and the schedule syncer read.
// The kind is not here: an activation whose declaration changed kind is
// broken (its connection or webhook token belongs to the old kind), never
// re-projected. An id that is not an activation is core.ErrTriggerNotFound.
//
// The org GitHub App installation an activation is bound to (config
// "installation") is the activation's, not the declaration's: the write keeps
// the row's CURRENT binding and ignores any in p. The UPDATE reads config at
// the row version it writes, so a binding committed after the reconciler
// read its snapshot is neither dropped nor overwritten with the old one.
func SetTriggerProjection(ctx context.Context, db orm.Context, id string, p core.TriggerProjection) error {
	if id == "" {
		return errors.New("trigger ID cannot be empty")
	}
	cfg := string(triggerConfigJSON(p.Config))
	res, err := db.Bun().NewUpdate().Model((*Trigger)(nil)).
		Set(projectionConfigSQL, cfg, cfg, core.ActivationInstallationKey, core.ActivationInstallationKey,
			core.ActivationInstallationKey, core.ActivationInstallationKey, cfg).
		Set("filter = ?", p.Filter).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Where("workflow_trigger IS NOT NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to set trigger projection: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return core.ErrTriggerNotFound
	}
	return nil
}

// UpgradeTriggerActivation moves activation id off the declared trigger from
// onto up.WorkflowTrigger (core.TriggerUpgrade), only while it still
// activates from: a second upgrader, or an edit that re-activated it, wins,
// and this reports false and writes nothing. The config keeps the row's own
// installation binding, as a projection does.
func UpgradeTriggerActivation(ctx context.Context, db orm.Context, id, from string, up core.TriggerUpgrade) (bool, error) {
	if id == "" || from == "" || up.WorkflowTrigger == "" {
		return false, errors.New("trigger ID, its current and its new declared trigger are required")
	}
	params, err := triggerJSONObject(up.Params)
	if err != nil {
		return false, err
	}
	var conn *string
	if up.ConnectionID != "" {
		conn = &up.ConnectionID
	}
	var moved bool
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		moved = false
		t, err := GetTrigger(ctx, db, id)
		if errors.Is(err, core.ErrTriggerNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockActivationSlot(ctx, db, t, up.WorkflowTrigger); err != nil {
			return err
		}
		free, err := activationSlotFree(ctx, db, t, up.WorkflowTrigger)
		if err != nil || !free {
			return err
		}
		cfg := string(triggerConfigJSON(up.Projection.Config))
		q := db.Bun().NewUpdate().Model((*Trigger)(nil))
		if up.Kind != core.TriggerKindSchedule {
			// Only a schedule has a schedule of its own.
			q = q.Set("own_schedule = NULL")
		}
		res, err := q.
			Set(projectionConfigSQL, cfg, cfg, core.ActivationInstallationKey, core.ActivationInstallationKey,
				core.ActivationInstallationKey, core.ActivationInstallationKey, cfg).
			Set("filter = ?", up.Projection.Filter).
			Set("workflow_trigger = ?", up.WorkflowTrigger).
			Set("kind = ?", up.Kind).
			Set("connection_id = ?", conn).
			Set("params = ?::jsonb", string(params)).
			Set("updated_at = NOW()").
			Where("id = ?", id).
			Where("workflow_trigger = ?", from).
			Where("updated_at = ?", up.ExpectedUpdatedAt).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to upgrade trigger activation: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		moved = n > 0
		return nil
	})
	return moved, err
}

// projectionConfigSQL is the new config: the projection without any
// "installation", plus the row's own "installation" when it has one. A
// projection that is not an object is stored as it is.
// Its placeholders: the projection twice, core.ActivationInstallationKey four
// times, the projection.
const projectionConfigSQL = `config = CASE WHEN jsonb_typeof(?::jsonb) = 'object'
	THEN (?::jsonb - ?::text) || CASE WHEN jsonb_typeof(config -> ?::text) = 'string'
		THEN jsonb_build_object(?::text, config -> ?::text) ELSE '{}'::jsonb END
	ELSE ?::jsonb END`

// ListAllWorkflowTriggerActivations lists every activation of a declared
// trigger, for the periodic reconcile.
func ListAllWorkflowTriggerActivations(ctx context.Context, db orm.Context) ([]*core.Trigger, error) {
	rows, err := ListTrigger(ctx, db,
		orm.WhereIsNotNull(TriggerFieldWorkflowTrigger),
		orm.WithOrderBy(TriggerFieldID, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list workflow trigger activations: %w", err)
	}
	return triggersToCore(rows)
}

// The two routing reads below spell `t.kind = 'integration' AND t.enabled`
// into the SQL rather than binding it: it is idx_triggers_integration's
// partial-index predicate, which the planner must see at plan time.

// listIntegrationTriggersSQL is every ENABLED integration trigger for one
// integration, with its connection's routing identity. The inner join drops
// triggers whose connection is gone, revoked or belongs to someone else: an
// event can only reach a trigger through its own owner's live personal
// connection, or through a live connection of the trigger's own org
// (control-plane docs/design/org-sharing.md §7). Whether the trigger's owner
// is still a member of that org is the firing's check (CreatorLeftOrg), as
// for every org trigger.
// Status is returned rather than filtered so a caller can tell needs_reauth
// apart.
var listIntegrationTriggersSQL = `SELECT ` + columnsOf[Trigger]("t") + `,
	c.external_account_id AS connection_account,
	c.status AS connection_status
FROM triggers t
JOIN connections c
	ON c.id = t.connection_id
	AND ((c.owner_kind = 'user' AND c.user_id = t.user_id)
		OR (c.owner_kind = 'org' AND c.org_id = t.org_id))
	AND c.deleted_at IS NULL
WHERE t.kind = 'integration'
	AND t.enabled
	AND t.config ->> 'integration' = ?0::text
ORDER BY t.id`

// ListIntegrationTriggers lists the routes an inbound event of one
// integration may take.
func ListIntegrationTriggers(ctx context.Context, db orm.Context, integration string) ([]*core.IntegrationTriggerRoute, error) {
	var rows []struct {
		Trigger
		ConnectionAccount *string `bun:"connection_account"`
		ConnectionStatus  string  `bun:"connection_status"`
	}
	if err := db.Bun().NewRaw(listIntegrationTriggersSQL, integration).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list integration triggers: %w", err)
	}
	out := make([]*core.IntegrationTriggerRoute, 0, len(rows))
	for i := range rows {
		t, err := triggerToCore(&rows[i].Trigger)
		if err != nil {
			return nil, err
		}
		route := &core.IntegrationTriggerRoute{Trigger: t, ConnectionStatus: rows[i].ConnectionStatus}
		if rows[i].ConnectionAccount != nil {
			route.ConnectionAccount = *rows[i].ConnectionAccount
		}
		out = append(out, route)
	}
	return out, nil
}

// listOrgIntegrationTriggersSQL is one org's ENABLED triggers of one
// integration whose connection is live and active (the routing join above),
// for a control-plane doorbell that names the org.
var listOrgIntegrationTriggersSQL = `SELECT ` + columnsOf[Trigger]("t") + `
FROM triggers t
JOIN connections c
	ON c.id = t.connection_id
	AND ((c.owner_kind = 'user' AND c.user_id = t.user_id)
		OR (c.owner_kind = 'org' AND c.org_id = t.org_id))
	AND c.deleted_at IS NULL
	AND c.status = 'active'
WHERE t.kind = 'integration'
	AND t.enabled
	AND t.config ->> 'integration' = ?0::text
	AND t.org_id = ?1::text
ORDER BY t.id`

// ListOrgIntegrationTriggers lists the enabled triggers of one integration
// in one org whose connection is live and active, with their source config:
// what a doorbell for that org asks to poll now.
func ListOrgIntegrationTriggers(ctx context.Context, db orm.Context, integration, orgID string) ([]*core.Trigger, error) {
	var rows []*Trigger
	if err := db.Bun().NewRaw(listOrgIntegrationTriggersSQL, integration, orgID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list the org's integration triggers: %w", err)
	}
	return triggersToCore(rows)
}

// listAccessRoutedTriggersSQL is every enabled integration trigger of one
// integration whose OWNER can see the event's (account, resource) per a
// snapshot refreshed at or after ?3. A stale snapshot routes nothing: access
// is only trusted while recently confirmed. A trigger that names a connection
// must name its own owner's live one; one with no connection (a delegated
// authority, e.g. GitHub via control-plane) is routed on access alone. The
// model is in 20261005061008_integration_event_access.sql. An org trigger may
// name a connection of its own org instead; the event still reaches it only
// on its owner's own access. A trigger bound to one of its org's GitHub App
// installations (config "installation") takes only that installation's
// events (?1 is the event's account: the installation id).
var listAccessRoutedTriggersSQL = `SELECT ` + columnsOf[Trigger]("t") + `
FROM triggers t
JOIN integration_event_access a
	ON a.user_id = t.user_id
	AND a.integration_id = ?0::text
	AND a.account_key = ?1::text
	AND a.resource_key = ?2::text
	AND a.refreshed_at >= ?3::timestamptz
LEFT JOIN connections c
	ON c.id = t.connection_id
WHERE t.kind = 'integration'
	AND t.enabled
	AND t.config ->> 'integration' = ?0::text
	AND (t.config ->> '` + core.ActivationInstallationKey + `' IS NULL OR t.config ->> '` + core.ActivationInstallationKey + `' = ?1::text)
	AND (
		t.connection_id IS NULL
		OR (c.id IS NOT NULL
			AND ((c.owner_kind = 'user' AND c.user_id = t.user_id)
				OR (c.owner_kind = 'org' AND c.org_id = t.org_id))
			AND c.deleted_at IS NULL AND c.status = 'active')
	)
ORDER BY t.id`

// ListAccessRoutedTriggers lists the enabled integration triggers an event
// about (account, resource) reaches: those whose owner holds a grant for it
// refreshed at or after freshAfter, and whose named connection (if any) is
// the owner's and active.
func ListAccessRoutedTriggers(ctx context.Context, db orm.Context, integration, account, resource string, freshAfter time.Time) ([]*core.Trigger, error) {
	var rows []*Trigger
	if err := db.Bun().NewRaw(listAccessRoutedTriggersSQL, integration, account, resource, freshAfter.UTC()).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list access-routed triggers: %w", err)
	}
	return triggersToCore(rows)
}

// TriggerMovedSince reports whether userID's trigger moved to another org with
// its project at or after since, from its change history. The move turning it on
// again counts too: its own row is stamped before the move commits, so what
// arrived in between would look later than the move.
func TriggerMovedSince(ctx context.Context, db orm.Context, userID, id string, since time.Time) (bool, error) {
	var moved bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM trigger_changes
WHERE user_id = ? AND trigger_id = ? AND created_at >= ? AND operation IN (?, ?))`,
		userID, id, since.UTC(), core.TriggerChangeOrgMoved, core.TriggerChangeOrgMoveResumed).Scan(ctx, &moved); err != nil {
		return false, fmt.Errorf("read whether a trigger moved: %w", err)
	}
	return moved, nil
}

// triggerLeftSource reports whether the trigger moved to another org since its
// event's accept read it, and the event came through what the move left behind:
// a connection it cleared, or an org's GitHub App installation. It holds the row
// FOR SHARE, which the move's write conflicts with, so the event is recorded
// wholly before the move, which then skips it (skipMovedTriggerEvents), or
// wholly after it. A trigger that is gone did not move.
func triggerLeftSource(tx context.Context, db orm.Context, id string, src core.TriggerEventSource) (bool, error) {
	var left bool
	err := db.Bun().NewRaw(`SELECT org_id IS DISTINCT FROM ?1::text
	AND (connection_id IS DISTINCT FROM ?2::text OR ?3::boolean)
FROM triggers WHERE id = ?0 FOR SHARE`, id, src.OrgID, src.ConnectionID, src.InstallationBacked).Scan(tx, &left)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check where a trigger listens: %w", err)
	}
	return left, nil
}

func triggerFromCore(t *core.Trigger) (*Trigger, error) {
	presets, err := triggerJSONObject(t.Presets)
	if err != nil {
		return nil, fmt.Errorf("marshal trigger presets: %w", err)
	}
	params, err := triggerJSONObject(t.Params)
	if err != nil {
		return nil, fmt.Errorf("marshal trigger params: %w", err)
	}
	enabled := t.Enabled
	row := &Trigger{
		ID:                t.ID,
		UserID:            t.UserID,
		OrgID:             t.OrgID,
		ProjectID:         t.ProjectID,
		WorktreeID:        t.WorktreeID,
		Name:              t.Name,
		Kind:              t.Kind,
		Enabled:           &enabled,
		Workflow:          t.Workflow,
		Presets:           presets,
		Params:            params,
		Message:           t.Message,
		Config:            triggerConfigJSON(t.Config),
		CreatedAt:         t.CreatedAt,
		UpdatedAt:         t.UpdatedAt,
		NotifyOnComplete:  t.NotifyOnComplete,
		Filter:            t.Filter,
		ConnectionID:      t.ConnectionID,
		WorkflowTrigger:   t.WorkflowTrigger,
		NoMachine:         t.NoMachine,
		ActingIdentity:    t.ActingIdentity.OrOwner(),
		PlacementPriority: t.PlacementPriority,
		// 0 (no override) is NULL, which triggers_concurrency_overrides_positive
		// requires.
		ConcurrencyMaxRunning:       concurrencyColumn(t.Concurrency.MaxRunning),
		ConcurrencyMaxRunningPerKey: concurrencyColumn(t.Concurrency.MaxRunningPerKey),
		ConcurrencyPerMember:        concurrencyColumn(t.Concurrency.PerMember),
	}
	// None is NULL, never JSON null.
	if t.OwnSchedule != nil {
		if row.OwnSchedule, err = json.Marshal(t.OwnSchedule); err != nil {
			return nil, fmt.Errorf("marshal trigger own schedule: %w", err)
		}
	}
	// A no-machine trigger's empty daemon is NULL, which is what
	// triggers_no_machine_names_no_daemon_check pairs with no_machine.
	if t.DaemonID != "" {
		daemonID := t.DaemonID
		row.DaemonID = &daemonID
	}
	if t.MachinePoolID != "" {
		poolID := t.MachinePoolID
		row.MachinePoolID = &poolID
	}
	if !t.Enabled && t.PausedReason != "" {
		reason := t.PausedReason
		row.PausedReason = &reason
	}
	if t.UnattendedFunding != "" {
		funding := string(t.UnattendedFunding)
		row.UnattendedFunding = &funding
	}
	return row, nil
}

func triggerToCore(row *Trigger) (*core.Trigger, error) {
	presets := map[string]string{}
	if err := triggerJSONInto(row.Presets, &presets); err != nil {
		return nil, fmt.Errorf("unmarshal trigger presets (trigger %s): %w", row.ID, err)
	}
	params := map[string]any{}
	if err := triggerJSONInto(row.Params, &params); err != nil {
		return nil, fmt.Errorf("unmarshal trigger params (trigger %s): %w", row.ID, err)
	}
	var config json.RawMessage
	if len(row.Config) > 0 {
		config = append(json.RawMessage(nil), row.Config...)
	}
	t := &core.Trigger{
		ID:                row.ID,
		UserID:            row.UserID,
		OrgID:             row.OrgID,
		ProjectID:         row.ProjectID,
		WorktreeID:        row.WorktreeID,
		Name:              row.Name,
		Kind:              row.Kind,
		Enabled:           row.Enabled != nil && *row.Enabled,
		Workflow:          row.Workflow,
		Presets:           presets,
		Params:            params,
		Message:           row.Message,
		Config:            config,
		Filter:            row.Filter,
		ConnectionID:      row.ConnectionID,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
		NoMachine:         row.NoMachine,
		ActingIdentity:    row.ActingIdentity,
		NotifyOnComplete:  row.NotifyOnComplete,
		WorkflowTrigger:   row.WorkflowTrigger,
		PlacementPriority: row.PlacementPriority,
		Concurrency: core.TriggerConcurrency{
			MaxRunning:       concurrencyValue(row.ConcurrencyMaxRunning),
			MaxRunningPerKey: concurrencyValue(row.ConcurrencyMaxRunningPerKey),
			PerMember:        concurrencyValue(row.ConcurrencyPerMember),
		},
	}
	if len(row.OwnSchedule) > 0 {
		if err := json.Unmarshal(row.OwnSchedule, &t.OwnSchedule); err != nil {
			return nil, fmt.Errorf("unmarshal trigger own schedule (trigger %s): %w", row.ID, err)
		}
	}
	if row.DaemonID != nil {
		t.DaemonID = *row.DaemonID
	}
	if row.MachinePoolID != nil {
		t.MachinePoolID = *row.MachinePoolID
	}
	if row.UnattendedFunding != nil {
		t.UnattendedFunding = core.UnattendedFunding(*row.UnattendedFunding)
	}
	// A reason the previous release left on a trigger it re-enabled (it
	// does not know the column) means nothing.
	if row.PausedReason != nil && !t.Enabled {
		t.PausedReason = *row.PausedReason
		t.PausedAt, t.PauseNoticeFor = row.PausedAt, row.PauseNoticeFor
	}
	return t, nil
}

// concurrencyColumn stores one concurrency override: 0 (none) is NULL. A cap
// above the column's range is stored as its largest value: no pool runs that
// many runs, so it caps nothing either way (the handler refuses it first).
func concurrencyColumn(v uint32) *int32 {
	if v == 0 {
		return nil
	}
	if v > math.MaxInt32 {
		v = math.MaxInt32
	}
	n := int32(v)
	return &n
}

// concurrencyValue reads one concurrency override back: NULL (and anything
// the CHECK would have refused) is 0, no override.
func concurrencyValue(v *int32) uint32 {
	if v == nil || *v <= 0 {
		return 0
	}
	return uint32(*v)
}

func triggersToCore(rows []*Trigger) ([]*core.Trigger, error) {
	out := make([]*core.Trigger, 0, len(rows))
	for _, row := range rows {
		t, err := triggerToCore(row)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// triggerJSONObject always produces a jsonb OBJECT, never a JSON null: a nil
// Go map marshals to `null`, which reads back as a nil map and would force
// every consumer to nil-check a field the schema declares NOT NULL with a
// '{}' default.
func triggerJSONObject[V any](m map[string]V) (json.RawMessage, error) {
	if m == nil {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(m)
}

// triggerConfigJSON passes a stored config through, substituting an empty
// object for an absent one so the NOT NULL column is always satisfied.
func triggerConfigJSON(config json.RawMessage) json.RawMessage {
	if len(config) == 0 {
		return json.RawMessage(`{}`)
	}
	return config
}

func triggerJSONInto(raw []byte, out any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// TriggerExtra carries fields on Trigger that are NOT columns — computed
// values, transient state, anything derived rather than stored. Trigger is
// embedded on TriggerExtra (see trigger_orm.go), so a field added here is a field on
// every Trigger value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type TriggerExtra struct {
}

// The Inbox's notices of control-plane docs/design/org-provider-accounts.md
// §11.3 and §11.4: an automation paused because none of its org's accounts
// could run it, and the automations still on their owner's own accounts in a
// team org. The sweep that emails about them is trigger_notices_repo_ext.go.

// noOrgAccountPause selects the triggers this release paused for want of an
// org account: still paused for it, with the time of the pause.
func noOrgAccountPause(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Where("enabled = false").Where("paused_reason = ?", core.TriggerPausedNoOrgAccount).
		Where("paused_at IS NOT NULL").Where("org_id IS NOT NULL")
}

// HasNoOrgAccountPauses reports whether any trigger is paused for want of an
// org account, so an inbox read with none asks no one about anything.
func HasNoOrgAccountPauses(ctx context.Context, db orm.Context) (bool, error) {
	return noOrgAccountPause(db.Bun().NewSelect().Model((*Trigger)(nil))).Limit(1).Exists(ctx)
}

// ListNoOrgAccountPauses returns the triggers paused for want of an org account
// that userID owns, or that belong to one of adminOrgIDs (the orgs they own or
// administer), newest pause first.
func ListNoOrgAccountPauses(ctx context.Context, db orm.Context, userID string, adminOrgIDs []string) ([]*core.Trigger, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	var rows []*Trigger
	q := noOrgAccountPause(db.Bun().NewSelect().Model(&rows))
	if len(adminOrgIDs) > 0 {
		q = q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Where("user_id = ?", userID).WhereOr("org_id IN (?)", bun.List(adminOrgIDs))
		})
	} else {
		q = q.Where("user_id = ?", userID)
	}
	if err := q.Order("paused_at DESC", "id").Limit(200).Scan(ctx); err != nil {
		return nil, err
	}
	return triggersToCore(rows)
}

// ListPersonallyFundedTriggers returns userID's triggers of an org whose runs
// may spend their own accounts: stamped any, or before the stamp (NULL),
// oldest first.
func ListPersonallyFundedTriggers(ctx context.Context, db orm.Context, userID string) ([]*core.Trigger, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	var rows []*Trigger
	if err := db.Bun().NewSelect().Model(&rows).Where("user_id = ?", userID).Where("org_id IS NOT NULL").
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Where("unattended_funding IS NULL").WhereOr("unattended_funding = ?", core.UnattendedFundingAny)
		}).Order("created_at", "id").Scan(ctx); err != nil {
		return nil, err
	}
	return triggersToCore(rows)
}
