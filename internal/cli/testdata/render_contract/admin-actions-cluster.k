"""
render contract — a CLUSTER env that enables admin actions: the forge-built service gets the internal admin listener's port (forge-admin, h2c, never exposed), its env (FORGE_ADMIN_ADDR and the key, issuer and audience files) and an optional volume of the admin_jwks Secret, which is listed once for its namespace as a control-plane secret; the worker, and the service `web` whose process (the binary's `web` command) serves no admin action (forge_admin_serves names only `server`), get none of it.
"""
# kcl-args: env="prod" forge_admin_serves="{\"binary\":\"acme\",\"commands\":[[\"server\"]]}"

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}
_build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    cluster_target = _prod
    admin_actions = forge.AdminActions {
        enabled = True
        roles = {support = forge.AdminRole {members = ["ana@acme.test"]}}
    }
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/acme", build = _build, args = ["server"], ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = forge.OnCluster {target = _prod}}
        fw.Workload {name = "web", image = "ghcr.io/acme/acme", build = _build, args = ["web"], ports = [fw.Port {name = "http", port = 8081}], runtime = forge.OnCluster {target = _prod}}
        fw.Workload {name = "worker", kind = "worker", image = "ghcr.io/acme/acme", build = _build, args = ["worker"], runtime = forge.OnCluster {target = _prod}}
    ]
})
