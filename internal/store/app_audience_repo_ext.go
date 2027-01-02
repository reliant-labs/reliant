// Copyright (c) 2026 Reliant Labs
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// The outbox of who can open each hosted app's project (app_audience_outbox,
// internal/appaudience). Database triggers write it, in the transaction of
// every change of a project, its members or an app's link
// (db/migrations/*_app_audience_outbox.up.sql); these are the sender's reads
// and writes. Every time in it is the database's clock, as the triggers' are.

// appAudienceDue is the rows a send is waiting on: behind their version, with
// an app id to send to.
const appAudienceDue = `version > sent_version AND hosted_app_id IS NOT NULL`

// AppAudienceClaim is one due app, claimed for one attempt.
type AppAudienceClaim struct {
	OrgID   string `bun:"org_id"`
	AppName string `bun:"app_name"`
	// Attempts counts this one, since the row was last marked or answered.
	Attempts int `bun:"attempts"`
}

// ClaimAppAudience claims the app that has been due the longest and holds it
// for lease, so replicas do not send one app at once; nil with none due. A
// change marks the row due again at once, so a claim never delays a newer
// version.
func ClaimAppAudience(ctx context.Context, db orm.Context, lease time.Duration) (*AppAudienceClaim, error) {
	var claims []AppAudienceClaim
	// A materialized CTE: a subquery in FROM may be run again per row, and
	// claim more than its LIMIT.
	if err := db.Bun().NewRaw(`
		WITH due AS MATERIALIZED (
			SELECT org_id, app_name FROM app_audience_outbox
			 WHERE `+appAudienceDue+` AND next_attempt_at <= now()
			 ORDER BY next_attempt_at, org_id, app_name LIMIT 1 FOR UPDATE SKIP LOCKED)
		UPDATE app_audience_outbox o SET attempts = o.attempts + 1,
			next_attempt_at = clock_timestamp() + ?0 * interval '1 millisecond'
		FROM due
		WHERE o.org_id = due.org_id AND o.app_name = due.app_name
		RETURNING o.org_id, o.app_name, o.attempts`, lease.Milliseconds()).Scan(ctx, &claims); err != nil {
		return nil, fmt.Errorf("claim a due app audience: %w", err)
	}
	if len(claims) == 0 {
		return nil, nil
	}
	return &claims[0], nil
}

// AppAudienceState is who can open one app's project now, and the version that
// says so.
type AppAudienceState struct {
	Version     int64  `bun:"version"`
	HostedAppID string `bun:"hosted_app_id"`
	// ProjectID and OwnerUserID are "" when no project holds the app: it has
	// no link, or its link's project is in another org.
	ProjectID     string `bun:"project_id"`
	OwnerUserID   string `bun:"owner_user_id"`
	SharedWithOrg bool   `bun:"shared_with_org"`
	// Deleted: the project is scheduled for deletion.
	Deleted bool `bun:"deleted"`
	// ChosenByPerson: a person chose this project for the app.
	ChosenByPerson bool `bun:"chosen_by_person"`
	// MemberUserIDs is everyone named on the project, whatever their role.
	MemberUserIDs []string `bun:"member_user_ids,array"`
}

// ReadAppAudience reads the app's version and state in ONE statement, so that
// an older state can never go out under a newer version. The app id is the
// link's, and the row's last known one only for a link without one. false when
// the app has no row (any more).
func ReadAppAudience(ctx context.Context, db orm.Context, orgID, appName string) (AppAudienceState, bool, error) {
	var state AppAudienceState
	err := db.Bun().NewRaw(`
		SELECT o.version,
			COALESCE(NULLIF(l.hosted_app_id, ''), o.hosted_app_id, '') AS hosted_app_id,
			COALESCE(p.id, '') AS project_id,
			COALESCE(p.user_id, '') AS owner_user_id,
			COALESCE(p.visibility = 'org', FALSE) AS shared_with_org,
			p.delete_after IS NOT NULL AS deleted,
			p.id IS NOT NULL AND l.linked_by = ?2 AS chosen_by_person,
			ARRAY(SELECT m.user_id FROM project_members m WHERE m.project_id = p.id ORDER BY m.user_id) AS member_user_ids
		FROM app_audience_outbox o
		LEFT JOIN project_hosted_apps l ON l.org_id = o.org_id AND l.app_name = o.app_name
		LEFT JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
		WHERE o.org_id = ?0 AND o.app_name = ?1`, orgID, appName, AppLinkedByPerson).Scan(ctx, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return AppAudienceState{}, false, nil
	}
	if err != nil {
		return AppAudienceState{}, false, fmt.Errorf("read the app's audience: %w", err)
	}
	return state, true, nil
}

// MarkAppAudienceSent records that the control plane answered for version. A
// row marked again since stays due, from that mark.
func MarkAppAudienceSent(ctx context.Context, db orm.Context, orgID, appName string, version int64) error {
	if _, err := db.Bun().NewRaw(`
		UPDATE app_audience_outbox SET sent_version = GREATEST(sent_version, ?2),
			due_since = CASE WHEN version > ?2 THEN marked_at ELSE due_since END,
			attempts = 0, next_attempt_at = clock_timestamp()
		WHERE org_id = ?0 AND app_name = ?1`, orgID, appName, version).Exec(ctx); err != nil {
		return fmt.Errorf("record the sent app audience: %w", err)
	}
	return nil
}

// RetryAppAudience puts the next attempt wait from now. A row marked again
// since version was read keeps the change's own time: now.
func RetryAppAudience(ctx context.Context, db orm.Context, orgID, appName string, version int64, wait time.Duration) error {
	if _, err := db.Bun().NewRaw(`
		UPDATE app_audience_outbox SET next_attempt_at = clock_timestamp() + ?3 * interval '1 millisecond'
		WHERE org_id = ?0 AND app_name = ?1 AND version = ?2`, orgID, appName, version, wait.Milliseconds()).Exec(ctx); err != nil {
		return fmt.Errorf("put off the app audience: %w", err)
	}
	return nil
}

// SettleGoneAppAudience answers a row whose app the control plane does not
// have: it is dropped when the app has no link either, and otherwise counts as
// sent (a reused name's next link request brings the new id and marks it). A
// row marked again since version was read is left due.
func SettleGoneAppAudience(ctx context.Context, db orm.Context, orgID, appName string, version int64) error {
	res, err := db.Bun().NewRaw(`
		DELETE FROM app_audience_outbox o
		WHERE o.org_id = ?0 AND o.app_name = ?1 AND o.version = ?2
		  AND NOT EXISTS (SELECT 1 FROM project_hosted_apps l WHERE l.org_id = o.org_id AND l.app_name = o.app_name)`,
		orgID, appName, version).Exec(ctx)
	if err != nil {
		return fmt.Errorf("drop the gone app's audience: %w", err)
	}
	dropped, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("drop the gone app's audience: %w", err)
	}
	if dropped > 0 {
		return nil
	}
	return MarkAppAudienceSent(ctx, db, orgID, appName, version)
}

// RemarkAppAudience marks again up to limit apps not marked for age, oldest
// first, and gives up to limit linked apps that have no row one. It heals a
// copy the control plane lost or a change that was missed. It reports how many
// it marked.
//
// One app per statement: a change of a project locks its apps' rows in name
// order, and a statement holding two in another order could deadlock it.
func RemarkAppAudience(ctx context.Context, db orm.Context, age time.Duration, limit int) (int64, error) {
	var marked int64
	// markOne runs a statement that marks at most one app, until it marks
	// none or limit are marked.
	markOne := func(query string, args ...any) error {
		for range limit {
			res, err := db.Bun().NewRaw(query, args...).Exec(ctx)
			if err != nil {
				return fmt.Errorf("mark app audiences again: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("mark app audiences again: %w", err)
			}
			if n == 0 {
				return nil
			}
			marked += n
		}
		return nil
	}
	if err := markOne(`SELECT app_audience_mark(org_id, app_name, NULL) FROM (
		SELECT org_id, app_name FROM app_audience_outbox
		 WHERE marked_at < clock_timestamp() - ?0 * interval '1 millisecond'
		 ORDER BY marked_at LIMIT 1 FOR UPDATE SKIP LOCKED) stale`, age.Milliseconds()); err != nil {
		return marked, err
	}
	return marked, markOne(`SELECT app_audience_mark(org_id, app_name, hosted_app_id) FROM (
		SELECT l.org_id, l.app_name, l.hosted_app_id FROM project_hosted_apps l
		 WHERE NOT EXISTS (SELECT 1 FROM app_audience_outbox o WHERE o.org_id = l.org_id AND o.app_name = l.app_name)
		 ORDER BY l.org_id, l.app_name LIMIT 1) unmarked`)
}

// AppAudienceBacklog is how many apps are due and how long the oldest of them
// has been.
func AppAudienceBacklog(ctx context.Context, db orm.Context) (int, time.Duration, error) {
	var backlog struct {
		Due    int     `bun:"due"`
		Oldest float64 `bun:"oldest"`
	}
	if err := db.Bun().NewRaw(`
		SELECT count(*) AS due,
			COALESCE(extract(epoch FROM clock_timestamp() - min(due_since)), 0)::float8 AS oldest
		FROM app_audience_outbox WHERE `+appAudienceDue).Scan(ctx, &backlog); err != nil {
		return 0, 0, fmt.Errorf("read the unsent app audiences: %w", err)
	}
	return backlog.Due, time.Duration(max(backlog.Oldest, 0) * float64(time.Second)), nil
}
