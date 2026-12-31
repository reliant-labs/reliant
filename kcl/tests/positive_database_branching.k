"""
Positive test — ManagedDatabase.spec.branchFrom and spec.branching.

  1. A source database offers branches: grants to named envs and to previews
     of a template, a masking policy with per-table overrides, and a refresh
     interval. Absent forms default to [masked], the refresh to 24h and the
     unclassified rule to mask; the record carries them all.
  2. A target database branches from another env: the form defaults to
     masked, and a full branch may name a point in time.
  3. A preview instance may branch masked (or schema).
  4. A database that declares neither carries neither key.
"""

# kcl-args: env=preview-pr-3 forge_preview_of=preview forge_preview_expires_at="2026-11-15T12:00:00Z"

import forge

_b = forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [
        forge.ManagedDatabase {name = "plain", runtime = forge.OnHosted {}}
        forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {
            backup = {}
            branching = {
                allow = [{previewsOf = ["preview"]}, {environments = ["staging"], forms = ["masked", "schema"]}, {environments = ["prod-debug"], forms = ["full"]}]
                masking = {tables = {
                    audit_logs = {rows = "none"}
                    orders = {where = "created_at > now() - interval '90 days'"}
                    users = {columns = {bio = "text", stripe_customer_id = "hash"}}
                }}
                refreshEvery = "6h"
            }
        }}
        forge.ManagedDatabase {name = "copy", runtime = forge.OnHosted {}, spec = {branchFrom = {environment = "prod", database = "shop"}}}
        forge.ManagedDatabase {name = "ledger", runtime = forge.OnHosted {}, spec = {branchFrom = {environment = "prod", form = "schema"}}}
        forge.ManagedDatabase {name = "offers-full", runtime = forge.OnHosted {}, spec = {branching = {allow = [{environments = ["prod-debug"], forms = ["full"]}]}}}
    ]
}

output = forge.render(_b)
_rec = {m.metadata.name: m for m in output.manifests if m.kind == "ManagedDatabase"} if output.manifests else {}
_ent = {d.name: d for d in output.databases}
_shop = _ent["shop"].spec.branching

assert_plain_declares_neither = "branchFrom" not in _ent["plain"].spec and "branching" not in _ent["plain"].spec
assert_grant_forms_default_masked = _shop.allow[0] == {previewsOf = ["preview"], forms = ["masked"]}
assert_grant_forms_kept = _shop.allow[1].forms == ["masked", "schema"] and _shop.allow[2].forms == ["full"]
assert_refresh_kept = _shop.refreshEvery == "6h"
assert_unclassified_default = _shop.masking.unclassified == "mask"
assert_table_rows_default = _shop.masking.tables.orders.rows == "all" and _shop.masking.tables.audit_logs.rows == "none"
assert_columns_kept = _shop.masking.tables.users.columns == {bio = "text", stripe_customer_id = "hash"}
assert_branch_form_default = _ent["copy"].spec.branchFrom == {environment = "prod", database = "shop", form = "masked"}
assert_branch_schema = _ent["ledger"].spec.branchFrom.form == "schema" and "database" not in _ent["ledger"].spec.branchFrom
assert_full_offer_needs_no_masking = "masking" not in _ent["offers-full"].spec.branching
assert_refresh_default = _ent["offers-full"].spec.branching.refreshEvery == "24h"
