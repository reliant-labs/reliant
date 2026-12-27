"""
Positive test — an env that enables admin actions, rendered without the
`forge_admin_serves` binding (a plain `kcl run`, or a project that declares no
admin action, for which forge binds nothing): no workload's process is known
to serve an action, so none gets the internal admin listener's port, env or
key volume, and no admin_jwks control-plane Secret is declared. The env's
admin_actions declaration is still rendered.
"""

import forge
import forge.workloads as fw

_dev = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev", connected_cluster = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", build = forge.GoBuild {cmd = "./cmd/acme"}, args = ["server"], ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = forge.OnCluster {target = _dev}}]
})

_spec = {w.name: w for w in output.workloads}["api"].spec

assert_no_admin_port = len([p for p in (_spec.ports or []) if p.name == "forge-admin"]) == 0
assert_no_admin_env = len([e for e in (_spec.env or []) if e.name.startswith("FORGE_ADMIN_")]) == 0
assert_no_admin_volume = len([v for v in (_spec.volumes or []) if v.name == "forge-admin"]) == 0
assert_no_admin_secret = len([s for s in (output.control_plane_secrets or []) if s.kind == "admin_jwks"]) == 0
assert_declaration_rendered = output.admin_actions.enabled == True
