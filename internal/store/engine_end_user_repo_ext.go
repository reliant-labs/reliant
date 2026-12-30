// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The queries over engine_end_users, Reliant Engine's end users
// (internal/endusers owns the rules; this file is their SQL). Every read and
// write is scoped by org: an end user of another org is missing, never
// another answer. Each exported func(ctx, db orm.Context, …) is also a method
// of EngineEndUserExtStore (engine_end_user_ext_store_gen.go).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// EngineEndUserExtra carries fields on EngineEndUser that are NOT columns — computed
// values, transient state, anything derived rather than stored. EngineEndUser is
// embedded on EngineEndUserExtra (see engine_end_user_orm.go), so a field added here is a field on
// every EngineEndUser value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type EngineEndUserExtra struct {
}

// errEndUserMissing is a missing end user: svcerr.NotFound, the answer for
// one of another org too.
func errEndUserMissing() error { return svcerr.NotFound("end user") }

// InsertEngineEndUserIfAbsent inserts u unless its org already has an end user
// with its external id, and reports whether it did. ON CONFLICT DO NOTHING
// raises no error, so two concurrent first uses both succeed and one row
// stays: read it back with GetEngineEndUserByExternalID.
func InsertEngineEndUserIfAbsent(ctx context.Context, db orm.Context, u *core.EndUser) (bool, error) {
	row, err := engineEndUserRow(u)
	if err != nil {
		return false, err
	}
	res, err := db.Bun().NewInsert().Model(row).
		ExcludeColumn(EngineEndUserFieldCreatedAt, EngineEndUserFieldUpdatedAt).
		On("CONFLICT (org_id, external_id) DO NOTHING").
		Returning("NULL").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("insert end user: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// upsertEngineEndUserSQL creates the end user, or replaces its display name
// and metadata. The WHERE leaves a row that already says exactly this
// untouched (its updated_at included), so a repeated upsert changes nothing;
// such a row is read back separately. (xmax = 0) is true for a row this
// statement inserted.
const upsertEngineEndUserSQL = `
INSERT INTO engine_end_users AS e (id, org_id, external_id, display_name, metadata)
VALUES (?0, ?1, ?2, ?3, ?4::jsonb)
ON CONFLICT (org_id, external_id) DO UPDATE
   SET display_name = EXCLUDED.display_name,
       metadata = EXCLUDED.metadata,
       updated_at = now()
 WHERE (e.display_name, e.metadata) IS DISTINCT FROM (EXCLUDED.display_name, EXCLUDED.metadata)
RETURNING ` + "e.id, e.org_id, e.external_id, e.display_name, e.metadata, e.created_at, e.updated_at, (e.xmax = 0) AS created"

// upsertedEndUser is a row upsertEngineEndUserSQL returns.
type upsertedEndUser struct {
	ID          string          `bun:"id"`
	OrgID       string          `bun:"org_id"`
	ExternalID  string          `bun:"external_id"`
	DisplayName *string         `bun:"display_name"`
	Metadata    json.RawMessage `bun:"metadata"`
	CreatedAt   time.Time       `bun:"created_at"`
	UpdatedAt   time.Time       `bun:"updated_at"`
	Created     bool            `bun:"created"`
}

// UpsertEngineEndUser creates u in its org (with u.ID) or replaces the
// existing end user's display name and metadata with u's, and returns the
// stored end user and whether this call created it. u.ID is used only when it
// creates.
func UpsertEngineEndUser(ctx context.Context, db orm.Context, u *core.EndUser) (*core.EndUser, bool, error) {
	row, err := engineEndUserRow(u)
	if err != nil {
		return nil, false, err
	}
	var out []upsertedEndUser
	if err := db.Bun().NewRaw(upsertEngineEndUserSQL, row.ID, row.OrgID, row.ExternalID, row.DisplayName, string(row.Metadata)).
		Scan(ctx, &out); err != nil {
		return nil, false, fmt.Errorf("upsert end user: %w", err)
	}
	if len(out) == 1 {
		o := out[0]
		eu, err := endUserFromRow(&EngineEndUser{ID: o.ID, OrgID: o.OrgID, ExternalID: o.ExternalID, DisplayName: o.DisplayName,
			Metadata: o.Metadata, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt})
		return eu, o.Created, err
	}
	// Unchanged: the WHERE skipped the update, so nothing was returned.
	eu, err := GetEngineEndUserByExternalID(ctx, db, u.OrgID, u.ExternalID)
	return eu, false, err
}

// GetEngineEndUserInOrg reads the end user id of orgID. A missing one, and
// one of another org, is svcerr.NotFound.
func GetEngineEndUserInOrg(ctx context.Context, db orm.Context, orgID, id string) (*core.EndUser, error) {
	return getEngineEndUserWhere(ctx, db, orgID, EngineEndUserFieldID, id)
}

// GetEngineEndUserByExternalID reads orgID's end user with externalID. A
// missing one is svcerr.NotFound.
func GetEngineEndUserByExternalID(ctx context.Context, db orm.Context, orgID, externalID string) (*core.EndUser, error) {
	return getEngineEndUserWhere(ctx, db, orgID, EngineEndUserFieldExternalID, externalID)
}

func getEngineEndUserWhere(ctx context.Context, db orm.Context, orgID, column, value string) (*core.EndUser, error) {
	if orgID == "" || value == "" {
		return nil, errEndUserMissing()
	}
	rows, err := ListEngineEndUser(ctx, db,
		orm.WhereEq(EngineEndUserFieldOrgID, orgID),
		orm.WhereEq(column, value),
		orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("get end user: %w", err)
	}
	if len(rows) == 0 {
		return nil, errEndUserMissing()
	}
	return endUserFromRow(rows[0])
}

// ListEngineEndUsersPage lists orgID's end users by external id, after
// afterExternalID ("" for the first page), at most limit of them.
func ListEngineEndUsersPage(ctx context.Context, db orm.Context, orgID, afterExternalID string, limit int) ([]*core.EndUser, error) {
	var rows []*EngineEndUser
	q := db.Bun().NewSelect().Model(&rows).
		ColumnExpr("?TableColumns").
		Where("org_id = ?", orgID).
		OrderExpr("external_id ASC").
		Limit(int64(limit))
	if afterExternalID != "" {
		q = q.Where("external_id > ?", afterExternalID)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list end users: %w", err)
	}
	out := make([]*core.EndUser, 0, len(rows))
	for _, r := range rows {
		eu, err := endUserFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, eu)
	}
	return out, nil
}

// WithEngineEndUserLifecycle serializes session exchange and deletion across
// replicas. The row lock and callback share a transaction; never retry the
// callback, which may have issued a token at an external authority.
func WithEngineEndUserLifecycle(ctx context.Context, db orm.Context, orgID, id string, fn func(context.Context) error) error {
	return db.RunTx(ctx, orm.TxOptions{Isolation: orm.ReadCommitted, MaxAttempts: 1}, func(ctx context.Context) error {
		var row EngineEndUser
		if err := db.Bun().NewSelect().Model(&row).
			Where("org_id = ?", orgID).Where("id = ?", id).
			For("UPDATE").Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errEndUserMissing()
			}
			return fmt.Errorf("lock end user: %w", err)
		}
		return fn(ctx)
	})
}

// HoldEngineEndUser locks the end user id FOR KEY SHARE until the caller's
// transaction ends, and reports whether it is there. Deleting the row, by
// whatever path, waits for that transaction; and while a deletion holds the
// row, this waits for it and then finds nothing. It takes no org: id is the
// one endusers.Service.Resolve answered for the caller's.
func HoldEngineEndUser(ctx context.Context, db orm.Context, id string) (bool, error) {
	var row EngineEndUser
	if err := db.Bun().NewSelect().Model(&row).
		Where("id = ?", id).
		For("KEY SHARE").Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("hold end user: %w", err)
	}
	return true, nil
}

// DeleteEngineEndUserInOrg deletes the end user id of orgID and reports
// whether there was one. The chats and runs attributed to it keep running and
// keep its id, so they stay limited as an end user's.
func DeleteEngineEndUserInOrg(ctx context.Context, db orm.Context, orgID, id string) (bool, error) {
	res, err := db.Bun().NewDelete().Model((*EngineEndUser)(nil)).
		Where("org_id = ?", orgID).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("delete end user: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func engineEndUserRow(u *core.EndUser) (*EngineEndUser, error) {
	if u == nil || u.ID == "" || u.OrgID == "" || u.ExternalID == "" {
		return nil, errors.New("end user: id, org and external id are required")
	}
	meta := u.Metadata
	if meta == nil {
		meta = map[string]string{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("end user metadata: %w", err)
	}
	return &EngineEndUser{ID: u.ID, OrgID: u.OrgID, ExternalID: u.ExternalID, DisplayName: u.DisplayName, Metadata: raw}, nil
}

func endUserFromRow(r *EngineEndUser) (*core.EndUser, error) {
	meta := map[string]string{}
	if len(r.Metadata) > 0 {
		if err := json.Unmarshal(r.Metadata, &meta); err != nil {
			return nil, fmt.Errorf("end user %s metadata: %w", r.ID, err)
		}
	}
	return &core.EndUser{ID: r.ID, OrgID: r.OrgID, ExternalID: r.ExternalID, DisplayName: r.DisplayName,
		Metadata: meta, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}, nil
}
