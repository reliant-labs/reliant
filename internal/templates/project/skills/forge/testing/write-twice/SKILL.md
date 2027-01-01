---
name: write-twice
description: "Check that a write is safe to repeat — tdd.WriteTwice, the test forge scaffolds for an rpc declared idempotent, how to give it a request and rows, what to ignore, and what it cannot see."
---

# Write twice: is a write safe to repeat?

A client that times out sends the same request again. An rpc that declares
`idempotent: true` (or `option idempotency_level = IDEMPOTENT;`) promises that
is safe. `tdd.WriteTwice` checks the promise: it makes the same call twice and
compares every table's rows after each.

## The scaffolded test

`forge generate` writes `handlers_write_twice_<rpc>_test.go` once for each rpc
that is all of these:

- unary, a write by name, and declared idempotent;
- a custom rpc still on forge's stub, so an upgrade never adds a test beside a
  finished handler;
- in a service whose test helpers have a migrated database (`DB orm.Context`
  in `Deps`, and SQL migrations).

It is yours, and deleting it is final. It skips while the rpc is a stub. Once
you implement the rpc it fails until the request is filled in:

```go
db := orders.NewMigratedTestDB(t)
svc := orders.NewTestOrders(t, orders.WithDB(db))
ctx := orders.AuthedContext(t)
g := seedplan.SeedGraph(t, db, "orders") // a valid row and its parents
tdd.WriteTwice(t, db, func() error {
	_, err := svc.CloseOrder(ctx, connect.NewRequest(&pb.CloseOrderRequest{Id: g.PK("orders")}))
	return err
})
```

`idempotency_key: true` does not select an rpc: scaffold writes it on every
Create, and forge does not enforce a key.

## By hand

For a finished handler, a CRUD rpc or a service method, call `tdd.WriteTwice`
in a test of your own. A `*sql.DB` goes in as `seedplan.StdDB(db)`. If a key
makes the write safe, send the same key in both calls.

## What fails

| Failure | Meaning |
|---|---|
| the first call must succeed | the request is not valid, or a row it needs is missing |
| the first call changed no row | the request does not exercise the write |
| the second call ended in a server fault | `Internal`, `Unknown`, `Unavailable`, … Another code passes: a repeated delete may answer `NotFound` |
| the second call changed the database | the rows added, removed and changed, by table |

`updated_at` is never compared. Leave out another harmless difference by name:

```go
tdd.WriteTwice(t, db, call,
	tdd.IgnoreColumns("sessions.last_seen_at"), // or "last_seen_at" in every table
	tdd.IgnoreTables("audit_log"))              // "audit.events" outside the public schema
```

Ignore a difference only when repeating it does no harm. A balance, a counter
or a second row in an outbox is the bug this test exists to find.

## What it cannot see

Emails, calls to other systems, jobs queued outside this database, two calls
at the same moment, a retry after a crash halfway, and a second response that
differs from the first. It proves the rule for the one request it sends.
