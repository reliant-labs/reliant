// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for GtmAdCap. The generated gtm_ad_cap_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: gtmAdCapRepo (a *crud.Repo[GtmAdCap]) and the
//     package-level GetGtmAdCapByID / ListGtmAdCap / CreateGtmAdCap / UpdateGtmAdCap / DeleteGtmAdCap
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     GtmAdCap struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of GtmAdCapExtStore (gtm_ad_cap_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindGtmAdCapBy(ctx context.Context, db orm.Context, /* args */) ([]*GtmAdCap, error) {
//		var rows []*GtmAdCap
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("currency = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveGtmAdCaps(ctx context.Context, db orm.Context) ([]*GtmAdCap, error) {
//		return ListGtmAdCap(ctx, db, orm.WhereEq("currency", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateGtmAdCapMasked per row (N round trips: it times out at scale). The
// generated UpdateGtmAdCapWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveGtmAdCaps(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*GtmAdCap)(nil)).
//			Set("currency = ?", to).
//			Set("updated_at = now()"). // a builder write is not the generated path: stamp it
//			Where("currency = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

// GtmAdCapExtra carries fields on GtmAdCap that are NOT columns — computed
// values, transient state, anything derived rather than stored. GtmAdCap is
// embedded on GtmAdCapExtra (see gtm_ad_cap_orm.go), so a field added here is a field on
// every GtmAdCap value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type GtmAdCapExtra struct {
}
