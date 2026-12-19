"""
Positive test — the optional ManagedDatabase features (backup retention,
storage autogrow, pooler, synchronous replication) and a pooled DatabaseRef.

  1. A database that declares none carries none of them: its spec is exactly
     what it was before the fields existed.
  2. A declared block carries its documented defaults (retentionDays 7,
     pooler mode transaction with 1 instance, dataDurability preferred), and
     only the declared block does.
  3. Declared values reach the hosted entity and the cluster record unchanged.
  4. The bounds are inclusive: retention 1 and 35, maxGiB == storageGiB,
     synchronous on 2 instances, dataDurability required on 3.
  5. `pooled = True` on a forge.DatabaseRef rides the hosted workload's
     databaseRef; an unpooled ref carries no `pooled` key at all.
"""

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

_hosted = forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [fw.Workload {
        name = "api"
        image = _img
        runtime = forge.OnHosted {}
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        env = {
            DATABASE_URL = forge.DatabaseRef {name = "orders", pooled = True}
            DIRECT_URL = forge.DatabaseRef {name = "orders"}
        }
    }]
    databases = [
        forge.ManagedDatabase {name = "plain", runtime = forge.OnHosted {}}
        forge.ManagedDatabase {name = "defaults", runtime = forge.OnHosted {}, spec = {
            instances = 2
            backup = {}
            pooler = {}
            synchronous = {}
        }}
        forge.ManagedDatabase {name = "orders", runtime = forge.OnHosted {}, spec = {
            instances = 3
            storageGiB = 20
            backup = {retentionDays = 35}
            storageAutogrow = {maxGiB = 20}
            pooler = {mode = "session", instances = 3}
            synchronous = {dataDurability = "required"}
        }}
        forge.ManagedDatabase {name = "floor", runtime = forge.OnHosted {}, spec = {backup = {retentionDays = 1}}}
    ]
}

_out = forge.render(_hosted)
_db = {d.name: d for d in _out.databases}
_env = {e.name: e for e in [w for w in _out.workloads if w.name == "api"][0].spec.env}

# 1: nothing declared, nothing carried.
assert_plain_declares_none = len([k for k in ["backup", "storageAutogrow", "pooler", "synchronous"] if k in _db["plain"].spec]) == 0
# 2: defaults inside declared blocks only.
assert_backup_default = _db["defaults"].spec.backup == {retentionDays = 7}
assert_pooler_default = _db["defaults"].spec.pooler == {mode = "transaction", instances = 1}
assert_synchronous_default = _db["defaults"].spec.synchronous == {dataDurability = "preferred"}
assert_defaults_no_autogrow = "storageAutogrow" not in _db["defaults"].spec
# 3 + 4: declared values, at their bounds.
assert_retention = _db["orders"].spec.backup.retentionDays == 35
assert_autogrow = _db["orders"].spec.storageAutogrow == {maxGiB = 20}
assert_pooler = _db["orders"].spec.pooler == {mode = "session", instances = 3}
assert_required = _db["orders"].spec.synchronous.dataDurability == "required"
assert_retention_floor = _db["floor"].spec.backup.retentionDays == 1
# 5: the pooled reference.
assert_pooled_ref = _env["DATABASE_URL"].databaseRef.pooled == True
assert_unpooled_ref_has_no_key = "pooled" not in _env["DIRECT_URL"].databaseRef

# 3 again, on a cluster: the record carries the declaration as written (a
# cluster deploy refuses the hosted-only features; KCL accepts them so one
# declaration can move between bindings).
_cluster = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "acme-dev"}
    databases = [
        forge.ManagedDatabase {name = "plain"}
        forge.ManagedDatabase {name = "orders", spec = {instances = 2, backup = {retentionDays = 14}, synchronous = {}}}
    ]
})
_rec = {m.metadata.name: m for m in _cluster.manifests if m.kind == "ManagedDatabase"}
assert_cluster_plain_declares_none = len([k for k in ["backup", "storageAutogrow", "pooler", "synchronous"] if k in _rec["plain"].spec]) == 0
assert_cluster_record_carries_backup = _rec["orders"].spec.backup.retentionDays == 14
assert_cluster_record_carries_synchronous = _rec["orders"].spec.synchronous.dataDurability == "preferred"
