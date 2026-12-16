---
name: authoring
description: Authoring a service proto — mark entities with `// forge:entity` and let scaffold inject their CRUD, declare every custom rpc yourself (CRUD is decided by the exact rpc name; `// forge:custom`), declare the authoritative route when two FKs reach one parent (`forge:ref`), and the shape in four lines (SQL is schema truth, proto is wire truth, an entity is both halves).
---

# Authoring a service proto

Wire package defaults and overrides: `forge skill load proto/package`.

## Authoring a service proto

Three rules cover what agents get wrong.

### 1. Mark entities, and let scaffold inject their CRUD

Give the message a leading `// forge:entity` comment. Bare `forge scaffold`
injects the missing CRUD quintet (Create/Get/Update/Delete/List) into the
service proto, writes the create-table migration pair, and declares the managed
`id` / `created_at` / `updated_at` fields.

```protobuf
// forge:entity
message Customer {
  string name = 2;
  string email = 3 [(buf.validate.field).string.email = true];
}
```

Declare fields in the message, not CLI grammar: enums, `optional` (nullable),
`buf.validate`, `forge:read-only` / `forge:secret` / `forge:append-only`,
`forge:generated <sql expr>` (same-row derived column),
`// forge:unique namespace,name` (above the message), and foreign keys.
Full vocabulary: `forge project annotations`.
Which marker keeps clients off a column your code owns (`forge:read-only`,
`forge:computed`, `forge:generated`, `forge:guards`, `forge:immutable`): the
decision table in `db/write-policy`.

Add `import "buf/validate/validate.proto";`; `forge generate` vendors it into
`proto/`. Fixed-length codes use `string.len = N` (currency 3, country 2) or
`string.const`: `buf lint` rejects `min_len == max_len`.

### 2. Every custom rpc is yours to declare

**Forge injects CRUD rpcs only.** A `FooRequest`/`FooResponse` pair creates no
rpc: declare it in the `service {}` block or `go build` fails:

```protobuf
service EstimateService {
  // CRUD quintet injected here by `forge scaffold`
  rpc RecalculateEstimate(RecalculateEstimateRequest) returns (RecalculateEstimateResponse);
}
```

`forge scaffold` emits an Unimplemented `*Service` stub in
`internal/handlers/<svc>/rpc_<name>.go`. For one rpc, use
`forge scaffold rpc <svc> <Name>`; it prints a proto snippet if undeclared.

**CRUD uses exact names.** Unary `Create<E>`, `Get<E>`, `Update<E>`,
`Delete<E>` or `List<Es>` gets CRUD wiring if `<E>` has a table and proto message.
Others get a stub, no page; their mutation hooks invalidate the whole service,
not just the entity. Use domain names, not names chosen to dodge CRUD.
Override a CRUD name explicitly:

```protobuf
// forge:custom — creating a task also wires its dependencies.
rpc CreateTask(CreateTaskRequest) returns (CreateTaskResponse);
```

It is then custom everywhere (stub, test row, no shim, no page). Mark every
CRUD-named rpc of a table and the table gets no CRUD wiring, page or seed root.
It keeps its store: the ORM projects every applied table, rpcs or not; keep a
table off it with `COMMENT ON TABLE t IS 'forge:no-entity'`.

Every rpc is closed to unauthenticated callers unless it carries
`auth_required: false` (`proto`, `auth`).

### 3. Declare the authoritative route when two FKs reach one parent

If `estimates.customer_id` and `estimates.job_id → jobs.customer_id` can
name different rows, `forge db seed` refuses them until you declare which
route wins. Decide while authoring the proto; comment on the FK in a migration:

```sql
COMMENT ON CONSTRAINT estimates_customer_id_fkey ON estimates IS
    'forge:ref derived-from=job_id';
```

| declaration | meaning |
|---|---|
| `forge:ref derived-from=<column>` | the route leaving by `<column>` decides; this column is seeded from it |
| `forge:ref authoritative` | this column is the truth; every other route to the parent is narrowed to agree |
| `forge:ref independent` | genuinely unrelated facts |

`authoritative` is usually right: the record states its own subject and the
longer route is a back-reference. Depth, and the cases forge resolves silently:
`db/seeding`.

### 4. Disambiguate duplicate service names

For same-named services in different proto packages, set
`option (forge.v1.service) = { codegen_name: "EngineRun" };` on all but one.
Generated names change; wire names do not. Depth: `proto`.

## The shape, in four lines

- **SQL is the schema truth.** `db/migrations/*.up.sql` is the single source; entity structs, the ORM, CRUD wiring and frontend pages are PROJECTIONS of the applied schema. Do not declare schema in proto.
- **Proto is the wire truth.** Services, rpcs, messages. The two evolve on independent clocks; generated conversions map their intersection by name.
- **An entity is both halves**: CRUD rpcs in the proto AND the matching table. One half alone generates honest nothing.
- **Draft, then `forge generate`.** It is a fast, exact oracle that fails loudly. Never reverse-engineer forge's `internal/**` for syntax.

The application lives under `internal/`, nested by role: `internal/handlers/<svc>/`
(one service — owned and generated files in one directory), `internal/workers/<name>/`,
`internal/operators/<name>/`, `internal/app/` (owned `providers.go` + owned,
reconciled `compose.go`), `internal/db/`. `pkg/` is the generated substrate the app imports;
`cmd/` is entrypoints only. Full tree and the composition root: `architecture`.
