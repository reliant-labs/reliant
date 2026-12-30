// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ThreadRequestSnapshot. The generated thread_request_snapshot_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: threadRequestSnapshotRepo (a *crud.Repo[ThreadRequestSnapshot]) and the
//     package-level GetThreadRequestSnapshotByID / ListThreadRequestSnapshot / CreateThreadRequestSnapshot / UpdateThreadRequestSnapshot / DeleteThreadRequestSnapshot
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ThreadRequestSnapshot struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of ThreadRequestSnapshotExtStore (thread_request_snapshot_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindThreadRequestSnapshotBy(ctx context.Context, db orm.Context, /* args */) ([]*ThreadRequestSnapshot, error) {
//		var rows []*ThreadRequestSnapshot
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("snapshot = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveThreadRequestSnapshots(ctx context.Context, db orm.Context) ([]*ThreadRequestSnapshot, error) {
//		return ListThreadRequestSnapshot(ctx, db, orm.WhereEq("snapshot", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateThreadRequestSnapshotMasked per row (N round trips: it times out at scale). The
// generated UpdateThreadRequestSnapshotWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveThreadRequestSnapshots(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*ThreadRequestSnapshot)(nil)).
//			Set("snapshot = ?", to).
//			Set("updated_at = now()"). // a builder write is not the generated path: stamp it
//			Where("snapshot = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// GetThreadRequestSnapshot returns what threadID's last served turn asked its provider for, or
// found false when nothing is recorded.
func GetThreadRequestSnapshot(ctx context.Context, db orm.Context, threadID string) (snapshot string, found bool, err error) {
	err = db.Bun().NewSelect().Model((*ThreadRequestSnapshot)(nil)).Column("snapshot").
		Where("thread_id = ?", threadID).Scan(ctx, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the thread's last request: %w", err)
	}
	return snapshot, true, nil
}

// PutThreadRequestSnapshot records snapshot as what threadID's turn dispatched at turnAt asked for.
// A turn dispatched later stands. An unchanged snapshot keeps its stored value, so its text (which
// can be large) is not rewritten, but turn_at still moves: otherwise a late retry of an older turn
// could replace it.
func PutThreadRequestSnapshot(ctx context.Context, db orm.Context, threadID, snapshot string, turnAt time.Time) error {
	_, err := db.Bun().NewRaw(`INSERT INTO thread_request_snapshots AS t (thread_id, snapshot, turn_at, updated_at)
		VALUES (?0, ?1, ?2, now())
		ON CONFLICT (thread_id) DO UPDATE SET
		    snapshot = CASE WHEN t.snapshot = EXCLUDED.snapshot THEN t.snapshot ELSE EXCLUDED.snapshot END,
		    turn_at = EXCLUDED.turn_at, updated_at = EXCLUDED.updated_at
		WHERE t.turn_at <= EXCLUDED.turn_at`,
		threadID, snapshot, turnAt.UTC()).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record the thread's last request: %w", err)
	}
	return nil
}

// ThreadRequestSnapshotExtra carries fields on ThreadRequestSnapshot that are NOT columns — computed
// values, transient state, anything derived rather than stored. ThreadRequestSnapshot is
// embedded on ThreadRequestSnapshotExtra (see thread_request_snapshot_orm.go), so a field added here is a field on
// every ThreadRequestSnapshot value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ThreadRequestSnapshotExtra struct {
}
