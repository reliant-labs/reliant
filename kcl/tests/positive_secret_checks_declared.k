"""
Positive test — secret_checks = "declared" is projected, so the deploy checks
Secrets by owner; unset (and "live") render no key, which reads the Secrets.
"""

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", platform = "amd64"}

_bundle = forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _prod
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
}

output = forge.render(_bundle | {secret_checks = "declared"})

assert_declared_is_projected = output.secret_checks == "declared"
assert_live_is_not_projected = "secret_checks" not in forge.render(_bundle | {secret_checks = "live"})
assert_unset_is_not_projected = "secret_checks" not in forge.render(_bundle)
