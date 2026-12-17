// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for GtmWorkAttempt. The generated gtm_work_attempt_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: gtmWorkAttemptRepo (a *crud.Repo[GtmWorkAttempt]) and the
//     package-level GetGtmWorkAttemptByPK / ListGtmWorkAttempt / CreateGtmWorkAttempt / UpsertGtmWorkAttempt, keyed by
//     the whole composite key (org_id, workflow_key, subject_kind, subject_id), plus UpdateGtmWorkAttempt / DeleteGtmWorkAttemptByPK
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     GtmWorkAttempt struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of GtmWorkAttemptExtStore (gtm_work_attempt_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindGtmWorkAttemptBy(ctx context.Context, db orm.Context, /* args */) ([]*GtmWorkAttempt, error) {
//		var rows []*GtmWorkAttempt
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("state = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveGtmWorkAttempts(ctx context.Context, db orm.Context) ([]*GtmWorkAttempt, error) {
//		return ListGtmWorkAttempt(ctx, db, orm.WhereEq("state", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateGtmWorkAttemptMasked per row (N round trips: it times out at scale). The
// generated UpdateGtmWorkAttemptWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveGtmWorkAttempts(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*GtmWorkAttempt)(nil)).
//			Set("state = ?", to).
//			Set("updated_at = now()"). // a builder write is not the generated path: stamp it
//			Where("state = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

// GtmWorkAttemptExtra carries fields on GtmWorkAttempt that are NOT columns — computed
// values, transient state, anything derived rather than stored. GtmWorkAttempt is
// embedded on GtmWorkAttemptExtra (see gtm_work_attempt_orm.go), so a field added here is a field on
// every GtmWorkAttempt value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type GtmWorkAttemptExtra struct {
}
