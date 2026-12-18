// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for MemoryThreadPolicy. The generated memory_thread_policy_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: memoryThreadPolicyRepo (a *crud.Repo[MemoryThreadPolicy]) and the
//     package-level GetMemoryThreadPolicyByID / ListMemoryThreadPolicy / CreateMemoryThreadPolicy / UpdateMemoryThreadPolicy / DeleteMemoryThreadPolicy
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     MemoryThreadPolicy struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of MemoryThreadPolicyExtStore (memory_thread_policy_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindMemoryThreadPolicyBy(ctx context.Context, db orm.Context, /* args */) ([]*MemoryThreadPolicy, error) {
//		var rows []*MemoryThreadPolicy
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("chat_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveMemoryThreadPolicies(ctx context.Context, db orm.Context) ([]*MemoryThreadPolicy, error) {
//		return ListMemoryThreadPolicy(ctx, db, orm.WhereEq("chat_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateMemoryThreadPolicyMasked per row (N round trips: it times out at scale). The
// generated UpdateMemoryThreadPolicyWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveMemoryThreadPolicies(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*MemoryThreadPolicy)(nil)).
//			Set("chat_id = ?", to).
//			Where("chat_id = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
)

// MemoryThreadPolicyExtra carries fields on MemoryThreadPolicy that are NOT columns — computed
// values, transient state, anything derived rather than stored. MemoryThreadPolicy is
// embedded on MemoryThreadPolicyExtra (see memory_thread_policy_orm.go), so a field added here is a field on
// every MemoryThreadPolicy value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type MemoryThreadPolicyExtra struct {
}

// RecordMemoryThreadPolicy records the memory policy a thread runs under,
// once (MEMORY_DESIGN.md §3.6): the first turn that knows it writes it, and a
// thread that already has one keeps it. inserted reports whether this call
// wrote the row.
func RecordMemoryThreadPolicy(ctx context.Context, db orm.Context, threadID, chatID string, read []string, write, from string) (inserted bool, err error) {
	res, err := db.Bun().NewRaw(`INSERT INTO memory_thread_policies (thread_id, chat_id, read_namespaces, write_namespace, resolved_from)
VALUES (?, ?, ?::text[], ?, ?) ON CONFLICT (thread_id) DO NOTHING`, threadID, chatID, orm.Arg(read), write, from).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("record memory thread policy: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record memory thread policy: %w", err)
	}
	return n > 0, nil
}
