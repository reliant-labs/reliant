"""
Positive test — a workload's SLOs render into output.slos: only the enabled
ones, the kind, the window in days, the selector sorted, a latency
threshold, the burn windows (the SRE workbook's three by default, none when
alerts are off) and the service.name the workload's metrics carry. An env
patches one by name with forge.patch_slos (a lower target, or disabled).
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api"
    slos = [
        forge.Slo {
            name = "checkout-availability"
            description = "checkout succeeds"
            selector = forge.SloSelector {procedures = ["/shop.v1.OrderService/*", "/shop.v1.CheckoutService/*"], exclude_procedures = ["/shop.v1.CheckoutService/Health"]}
            availability = forge.SloAvailability {}
            target = 0.999
            labels = {team = "payments"}
        }
        forge.Slo {
            name = "search-latency"
            latency = forge.SloLatency {threshold = "250ms"}
            target = 0.95
            window = "7d"
            min_requests = 20
            alerts = forge.SloAlerts {enabled = False}
        }
        forge.Slo {
            name = "export-latency"
            latency = forge.SloLatency {threshold = "2.5s"}
            target = 0.9
        }
    ]
}

_bundle = lambda w: fw.Workload -> any {
    forge.render(forge.Bundle {
        project = "demo"
        env = "staging"
        observability = forge.Observability {}
        workloads = [w | {runtime = forge.OnCluster {target = _k3d}}]
    })
}

output = _bundle(_api)
_patched = _bundle(_api | {slos = forge.patch_slos(_api.slos, {"checkout-availability": {target = 0.99}, "export-latency": {enabled = False}})})
_none = _bundle(fw.Workload {name = "api", image = "ghcr.io/acme/api"})

_a = output.slos[0]
_l = output.slos[1]
assert_all_enabled_in_order = [s.name for s in output.slos] == ["checkout-availability", "search-latency", "export-latency"]
assert_availability = _a.workload == "api" and _a.service == "api" and _a.kind == "availability" and _a.target == 0.999 and _a.window_days == 28 and _a.min_requests == 100 and "latency_threshold" not in _a
assert_selector_sorted = _a.procedures == ["/shop.v1.CheckoutService/*", "/shop.v1.OrderService/*"] and _a.exclude_procedures == ["/shop.v1.CheckoutService/Health"]
assert_default_burn_windows = [[w.long, w.short, w.factor, w.severity] for w in _a.alerts] == [["1h", "5m", 14.4, "critical"], ["6h", "30m", 6, "critical"], ["72h", "6h", 1, "warning"]]
assert_labels_and_description = _a.labels == {team = "payments"} and _a.description == "checkout succeeds"
assert_latency = _l.kind == "latency" and _l.latency_threshold == "250ms" and _l.window_days == 7 and _l.min_requests == 20 and "procedures" not in _l
assert_alerts_off = _l.alerts == []
assert_fractional_threshold = output.slos[2].latency_threshold == "2.5s"
assert_patched_target = [s.target for s in _patched.slos] == [0.99, 0.95]
assert_patched_disabled = [s.name for s in _patched.slos] == ["checkout-availability", "search-latency"]
assert_absent_when_undeclared = "slos" not in _none
