"""
Positive test — an error budget renders every field (audit by default,
every SLO, refuse only an exhausted budget, critical burns block, features
frozen, no floor, thin passes), selectors and severities sorted. A
selector names an SLO the env declares, by name or by workload. An env with
no control plane may declare one in audit.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api"
    runtime = forge.OnCluster {target = _k3d}
    slos = [
        forge.Slo {name = "availability", availability = forge.SloAvailability {}, target = 0.999}
        forge.Slo {name = "latency", latency = forge.SloLatency {threshold = "500ms"}, target = 0.99}
    ]
}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {}}
    workloads = [_api]
})

_tuned = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {
        mode = "enforce", slos = ["api/latency", "api/availability"], min_remaining = 0.1
        block_on = ["warning", "critical"], freeze = "all", floor = True, on_thin = "fail"
    }}
    workloads = [_api]
})

_self_hosted_audit = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {slos = ["api/*"]}}
    workloads = [_api]
})

_unset = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {}
    delivery_policy = forge.DeliveryPolicy {}
    workloads = [_api]
})

_d = output.delivery_policy.error_budget
assert_defaults = _d == {mode = "audit", slos = ["*"], min_remaining = 0.0, block_on = ["critical"], freeze = "features", floor = False, on_thin = "pass"}
_t = _tuned.delivery_policy.error_budget
assert_tuned = _t.mode == "enforce" and _t.slos == ["api/availability", "api/latency"] and _t.min_remaining == 0.1 and _t.block_on == ["critical", "warning"] and _t.freeze == "all" and _t.floor == True and _t.on_thin == "fail"
assert_self_hosted_audit = _self_hosted_audit.delivery_policy.error_budget.slos == ["api/*"]
assert_absent_when_undeclared = "error_budget" not in _unset.delivery_policy
