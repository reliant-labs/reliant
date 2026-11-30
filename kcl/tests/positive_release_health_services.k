"""
Positive test — release_health.services declares the findings one service is
not judged on. The shape records only the services that skip something, each
skip list sorted; a policy with no services records no key.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_api = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]

_skipped = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {
        services = {
            "temporal-worker": forge.ReleaseHealthService {skip = ["latency", "ai_latency"]}
            "api": forge.ReleaseHealthService {skip = []}
        }
    }
    workloads = _api
})
assert_skipped = _skipped.release_health.services == {"temporal-worker": {"skip": ["ai_latency", "latency"]}}
# The rest of the policy is the default's.
assert_skipped_fail_on = _skipped.release_health.fail_on == ["alert_firing", "browser_errors", "browser_failed_requests", "browser_page_load", "error_rate", "new_issue", "probe_failed", "regressed_issue"]

# No service declares a skip: no key, the shape as before the field.
_none = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {window = "30m", services = {"api": forge.ReleaseHealthService {skip = []}}}
    workloads = _api
})
assert_no_services_key = "services" not in _none.release_health
