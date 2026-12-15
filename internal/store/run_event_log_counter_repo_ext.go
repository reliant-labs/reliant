// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for RunEventLogCounter. The generated run_event_log_counter_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: runEventLogCounterRepo (a *crud.Repo[RunEventLogCounter]) and the
//     package-level GetRunEventLogCounterByID / ListRunEventLogCounter / CreateRunEventLogCounter / UpdateRunEventLogCounter / DeleteRunEventLogCounter
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     RunEventLogCounter struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of RunEventLogCounterExtStore (run_event_log_counter_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindRunEventLogCounterBy(ctx context.Context, db orm.Context, /* args */) ([]*RunEventLogCounter, error) {
//		var rows []*RunEventLogCounter
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("chat_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveRunEventLogCounters(ctx context.Context, db orm.Context) ([]*RunEventLogCounter, error) {
//		return ListRunEventLogCounter(ctx, db, orm.WhereEq("chat_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateRunEventLogCounterMasked per row (N round trips: it times out at scale). The
// generated UpdateRunEventLogCounterWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveRunEventLogCounters(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*RunEventLogCounter)(nil)).
//			Set("chat_id = ?", to).
//			Where("chat_id = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

// RunEventLogCounterExtra carries fields on RunEventLogCounter that are NOT columns — computed
// values, transient state, anything derived rather than stored. RunEventLogCounter is
// embedded on RunEventLogCounterExtra (see run_event_log_counter_orm.go), so a field added here is a field on
// every RunEventLogCounter value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type RunEventLogCounterExtra struct {
}
