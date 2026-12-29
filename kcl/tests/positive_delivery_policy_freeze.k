"""
Positive test — a deploy freeze renders its windows sorted by name, each in
the form it was declared (weekly or dated), with the defaults: enforce,
rollbacks allowed, overridable by a person with a reason. An env with no
control plane may declare one in audit (recorded, refusing nothing) or enforce
(forge judges it before it writes).
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", timezone = "America/New_York", reason = "no weekend deploys"}
            forge.FreezeWindow {name = "holidays", start = "2026-12-20", end = "2027-01-03T09:00", reason = "year-end freeze"}
        ]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_self_hosted_audit = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {mode = "audit", override = "none", allow_rollback = False, windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Sat 00:00", weekly_end = "Sun 23:59", reason = "no weekend deploys"}
        ]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_self_hosted_enforce = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "weekend", reason = "r", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_unfrozen = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_f = output.delivery_policy.freeze
assert_defaults = _f.mode == "enforce" and _f.allow_rollback == True and _f.override == "reason"
assert_sorted_by_name = [w.name for w in _f.windows] == ["holidays", "weekend"]
assert_dated = _f.windows[0].start == "2026-12-20" and _f.windows[0].end == "2027-01-03T09:00" and _f.windows[0].timezone == "UTC" and "weekly_start" not in _f.windows[0]
assert_weekly = _f.windows[1].weekly_start == "Fri 15:00" and _f.windows[1].weekly_end == "Mon 09:00" and _f.windows[1].timezone == "America/New_York" and "start" not in _f.windows[1]
assert_reason = _f.windows[1].reason == "no weekend deploys"
assert_self_hosted_audit = _self_hosted_audit.delivery_policy.freeze.mode == "audit" and _self_hosted_audit.delivery_policy.freeze.override == "none" and _self_hosted_audit.delivery_policy.freeze.allow_rollback == False
assert_absent_when_undeclared = "freeze" not in _unfrozen.delivery_policy
assert_self_hosted_enforce = _self_hosted_enforce.delivery_policy.freeze.mode == "enforce"
