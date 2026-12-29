---
name: branching
description: Start a database (a preview's, a debugging env's) as a copy of another env's database — ManagedDatabase spec.branchFrom {environment, database, form full|masked|schema} on the target, spec.branching {allow, masking, refreshEvery} on the source, why the source's offer is the authority, full never into a preview, what is recorded in the release shape, and that it is DECLARED ONLY until the Reliant control plane advertises branches-databases / masks-database-branches.
---

# Branching a database from another env

A preview starts with an empty database. Branching starts it with a copy of
another env's data instead: all of it (`full`), with personal data replaced
(`masked`), or the schema alone (`schema`).

> **Status: declared, not yet applied.** forge validates both declarations,
> renders them and records them in the release shape. A hosted deploy applies
> them only once the Reliant control plane advertises `branches-databases`
> (and `masks-database-branches` for the masked form). Until then forge
> **refuses** the deploy rather than let the field be dropped. A cluster you
> run refuses both for now. Nothing on this page copies data today.

## Two declarations, and who decides

```kcl
# deploy/kcl/prod/main.k: the SOURCE offers a masked copy to previews of the
# "preview" template, and a schema-only copy to staging.
_shop = forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {
    backup = {}
    branching = {
        allow = [
            {previewsOf = ["preview"]}                               # forms default to ["masked"]
            {environments = ["staging"], forms = ["masked", "schema"]}
            {environments = ["prod-debug"], forms = ["full"]}        # full: named persistent envs only
        ]
        masking = {                                                  # required when masked is offered
            unclassified = "mask"                                    # mask (default) | copy | refuse
            tables = {
                audit_logs = {rows = "none"}                         # schema only
                orders = {where = "created_at > now() - interval '90 days'"}
                users = {columns = {bio = "text", stripe_customer_id = "hash"}}
            }
        }
        refreshEvery = "24h"                                         # the masked base's rebuild: 1h-168h
    }
}}

# deploy/kcl/preview/main.k: the TEMPLATE every preview instance copies.
_shop = forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {
    branchFrom = {environment = "prod"}                              # form defaults to "masked"
}}
```

- **The source's offer is the authority.** A preview's `main.k` comes from a
  pull request, so a target can only *ask*. The platform admits a branch by
  reading the source env's **recorded** `branching` (its last release's
  shape), never the target's declaration. With no `branching`, nobody may
  branch the database.
- **Per database.** One env may branch `shop` masked and keep `ledger` empty.
  `branchFrom.database` names a source database with another name (default:
  the same name).
- **Same app.** The source env is another env of the same app.
- **Once, at bootstrap**, like `restore`, and never beside it: a database
  bootstraps from a backup of its own env (`restore`) or from a branch of
  another (`branchFrom`).

## Forms

| Form | The copy holds | Granted to |
|---|---|---|
| `masked` (default) | every row, or the declared subset, with personal data replaced: a copy of the source's **masked base**, rebuilt every `refreshEvery` | envs and previews |
| `schema` | the source's schema, no rows | envs and previews |
| `full` | every row as the source holds it; `pointInTime` (RFC3339) picks the recovery point | **named envs only** |

`full` into a preview is refused three times: the grant's KCL check
(`previewsOf` with `full`), the target's (a preview instance whose database
branches `full`), and the release shape's validation. A preview runs a pull
request's code, which must never see unmasked data.

A masked branch's data is as fresh as the base's last refresh. `pointInTime`
applies to `full` only.

## Masking

`masking` is the source owner's policy, on top of the column classification in
the migrations (`forge:pii=<kind>`, `forge:public — <reason>`, `forge:secret`).
Precedence: a `tables.<t>.columns` entry, then `forge:secret` (always nulled),
then the column markers, then keys and types (copied), then `unclassified`
(text-like columns: masked by default). Strategies: `keep`, `null`, `hash`,
`redact`, `email`, `name`, `phone`, `address`, `text`, `json-redact`, `ip`.
`rows = "none"` keeps a table's schema only; `where` keeps a subset, and **the
rows kept rows reference are kept too**, so references hold. Detail, the
library and why the base is never masked in place: `db/masking`.

## What is recorded

`forge env shape --json` carries each declaring database under `databases[]`,
with every default written out:

- `branch_from` holds `environment`, `database` (resolved), `form` and `point_in_time`.
- `branching` holds `allow[]` (`environments`, `previews_of`, `forms`), `masking` (`unclassified`, and `tables` with `rows`, `where` and `columns`) and `refresh_hours`.

Decoding these keys is the bundle feature `shape-database-branches`. Acting on
them is not: a control plane advertises `branches-databases` /
`masks-database-branches` by hand, in the change that copies data, and forge
checks for them before a hosted deploy writes anything.

## Not yet

- Applying either declaration (above). The control plane's side is to admit
  the branch against the recorded offer, keep the masked base, and branch
  from it. Commands to see a branch's status, reset it, refresh the masked
  base and print the masking plan come with it.
- A cluster you run: refused. Bind the database to `forge.OnHosted {}`.
- Seeding a preview instead (`seed` on the spec), and pulling a masked base
  into the local dev database.
