---
name: masking
description: Classify personal data in migrations with forge:pii=<kind> (email, name, phone, address, text, json, ip) and forge:public — <reason>, and build a masked copy of a postgres database into a new one with forge/pkg/dbmask — deterministic format-preserving fakes, unclassified text masked by default, forge:secret always nulled, per-table rows/where subsetting that keeps the parents of kept rows, the coverage plan, and why a copy is never masked in place.
---

# Masking personal data: `forge:pii` and `forge/pkg/dbmask`

A copy of production data is the most useful thing a preview, a debugging env or
`forge db analyze` can have, and the most dangerous. Forge's answer has two
halves: **the migrations say which columns hold personal data**, and
**`forge/pkg/dbmask` builds a copy with those values replaced**.

## Classify columns in migrations

```sql
COMMENT ON COLUMN users.email        IS 'forge:pii=email';
COMMENT ON COLUMN users.display_name IS 'forge:pii=name';
COMMENT ON COLUMN users.phone        IS 'forge:pii=phone';
COMMENT ON COLUMN orders.ship_to     IS 'forge:pii=address';
COMMENT ON COLUMN tickets.body       IS 'forge:pii — customers paste anything here';
COMMENT ON COLUMN events.payload     IS 'forge:pii=json';
COMMENT ON COLUMN sessions.client_ip IS 'forge:pii=ip';
COMMENT ON COLUMN products.title     IS 'forge:public — catalogue text, shown on the storefront';
```

| Marker | Means | Masked as |
|---|---|---|
| `forge:pii=email` | an email address | `first.last.<hex>@example.com` (compared case-insensitively) |
| `forge:pii=name` | a person's name | a fake first name, or first and last |
| `forge:pii=phone` | a phone number | every digit replaced, punctuation and length kept |
| `forge:pii=address` | a postal address | a fake street, plus a city line when the value had one |
| `forge:pii` / `=text` | free text | filler words about as long as the value |
| `forge:pii=json` | a json document | keys and structure kept; strings become filler, numbers 0 |
| `forge:pii=ip` | an IP address | 10.0.0.0/8 or fd00::/8, prefix length kept |
| `forge:public — <reason>` | holds nothing private | copied verbatim |

- The kind is checked: `forge:pii=emial`, two different kinds on one column, a
  `forge:public` with no reason, or `forge:public` beside `forge:pii` or
  `forge:secret` fails `forge generate` and `forge lint` (the column-markers
  lane), naming the column and line. `forge project annotations --kind column`
  prints the vocabulary.
- The marker shares the comment with other markers and prose:
  `'forge:pii=email forge:immutable — the login'`.
- It changes no generated code, no grant and no query. It is read only by a
  masking policy.
- A marker on a column whose type cannot hold that shape is fitted to the type:
  `forge:pii=phone` on a `bigint` column is hashed into a positive bigint.
- A table's `forge:public: <reason>` (the CRUD-ownership opt-out) also copies
  that table's *unclassified* columns verbatim. A column marker on it still wins.

## What a masked copy does to each column

Precedence, first match wins:

1. **A policy override** for the column (the data owner's per-table `columns`).
2. **`forge:secret`**: always nulled, or hashed when the column is NOT NULL. A
   policy can never keep one.
3. **`forge:pii=<kind>`**, then **`forge:public — <reason>`**.
4. **Keys**: primary keys, foreign-key columns and the columns foreign keys
   reference are copied. A foreign-key column is always written *exactly* as the
   column it references, so if `users.email` is `forge:pii=email`, every
   `orders.user_email` referencing it is masked to the same fake and the join
   still holds.
5. **The type**: numbers, booleans, times, uuids and enums are copied.
6. **Unclassified**: text, varchar, citext, json, bytea, inet and tsvector
   columns nothing classifies are **masked by default** (text → filler, json →
   json-redact, bytea → hashed bytes of the same length, inet → ip, tsvector →
   empty). A column of a type masking cannot fake (point, xml, a composite) is
   nulled, and when it is NOT NULL the plan asks you to classify it.

The policy's `unclassified` rule changes step 6: `mask` (the default), `copy`, or
`refuse` (planning fails while any text-like column is unclassified: use it to
make classification complete).

Every strategy is a keyed HMAC of the value: the same input gives the same output
everywhere in one copy, so joins and uniqueness hold. A unique column gets a short
distinguishing tag; a `varchar(n)` cap is never exceeded; generated columns are
recomputed by the target from the masked values. The key belongs to the
environment that holds the source and never travels with the copy.

## Subsetting rows

Per table: `rows = "none"` (schema only) or a `where` predicate over its own
columns. **The parents of kept rows are always kept**, so references hold: a
`where` on `users` keeps the users it selects *and* every user a kept order or
audit row references. To shrink a child table, give it its own `where` (it may
use a subquery: `order_id IN (SELECT id FROM orders WHERE …)`). A nullable
reference into a `rows = "none"` table is nulled; a NOT NULL one is refused at
plan time. Subsetting a table that kept rows reach again through a foreign-key
cycle (a self-referencing `manager_id`, say) is refused in this version: subset a
table outside the cycle, or keep every row of it.

## The library

```go
schema, err := dbmask.Inspect(ctx, sourceDB)          // tables, keys, comments, type classes
plan, err := dbmask.NewPlan(schema, dbmask.Policy{     // reads no rows
    Tables: map[string]dbmask.TablePolicy{
        "audit_logs": {Rows: dbmask.RowsNone},
        "orders":     {Where: "created_at > now() - interval '90 days'"},
        "users":      {Columns: map[string]dbmask.Strategy{"stripe_customer_id": dbmask.StrategyHash}},
    },
})
err = plan.CheckPredicates(ctx, sourceDB)              // EXPLAIN every where
res, err := dbmask.Copy(ctx, sourcePgx, targetPgx, plan, dbmask.Options{Salt: key})
```

- `NewPlan` returns a `*PlanError` listing every problem at once: an unknown
  table or column, a strategy the type cannot take, a NOT NULL column it would
  null, a constant on a unique column, a reference written differently from what
  it references. Each `ColumnPlan` carries `Strategy` and `ClassifiedBy`
  (`policy`, `secret`, `marker`, `foreign-key`, `key`, `table-public`, `type`,
  `unclassified`): the coverage report.
- `Copy` reads the source in one `REPEATABLE READ READ ONLY` snapshot and writes
  the target in one transaction (deferrable constraints deferred, the loaded
  tables' user triggers off while they load, identity and serial sequences moved
  past the copied keys, then `ANALYZE`). The target must already hold the schema
  (apply the same migrations) and **no rows** in any table it loads.
- `forge project libraries dbmask` prints the whole API.

## Never mask in place

Masking a database with `UPDATE` and then copying it physically (a base backup, a
volume snapshot, `CREATE DATABASE … TEMPLATE`) leaks: the old tuple versions stay
in the heap pages and in WAL full-page images until vacuum reclaims them, and a
physical copy carries them along. `dbmask` never writes the source, and refuses a
target table that already holds rows (`ErrTargetNotEmpty`) — which also refuses a
copy whose target is its own source. Build into a new database, then copy *that*
physically if you need to.

## What is declared, and what runs

- **Works today:** the markers, their checks in `forge generate` and `forge lint`,
  and `forge/pkg/dbmask` called from your own code or job (an anonymized snapshot
  for `forge db analyze --target dsn` is the obvious first use).
- **Declared, not yet applied:** a preview or another env *branching* a masked
  copy of a source env's database is declared on the ManagedDatabase
  (`spec.branchFrom` on the target, `spec.branching.masking` on the source:
  the KCL form of the policy above, which `dbmask.PolicyFromSpec` converts).
  A deploy applies it only on a Reliant control plane that advertises
  `masks-database-branches`; until then forge refuses it, and nothing builds
  a masked copy for you. Load `db/branching`.
