"""
Positive test — DeliveryPolicy.dora renders what counts as a failed change
and what restores service, each set sorted, and is absent when undeclared
(the default: a rollback within 24h). An env with no control plane may
declare one too: it blocks nothing.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        dora = forge.DoraPolicy {
            count_as_failure = ["obs_check_regressed", "alert:CheckoutErrors", "rollback", "issue_regressed", "issue_new_critical"]
            failure_window = "48h"
            restore_sources = ["release_ledger", "alert:CheckoutErrors"]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_defaults = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {dora = forge.DoraPolicy {}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_excluded_self_hosted = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {dora = forge.DoraPolicy {exclude_from_dora = True, failure_window = "168h"}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_undeclared = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_d = output.delivery_policy.dora
assert_signals_sorted = _d.count_as_failure == ["alert:CheckoutErrors", "issue_new_critical", "issue_regressed", "obs_check_regressed", "rollback"]
assert_window = _d.failure_window == "48h"
assert_restore_sorted = _d.restore_sources == ["alert:CheckoutErrors", "release_ledger"]
assert_included = _d.exclude_from_dora == False
_dd = _defaults.delivery_policy.dora
assert_defaults = _dd.count_as_failure == ["rollback"] and _dd.failure_window == "24h" and _dd.restore_sources == ["alert:DeployFailed", "release_ledger"] and _dd.exclude_from_dora == False
assert_excluded = _excluded_self_hosted.delivery_policy.dora.exclude_from_dora == True and _excluded_self_hosted.delivery_policy.dora.failure_window == "168h"
assert_absent_when_undeclared = "dora" not in _undeclared.delivery_policy
