"""
render contract — a HOSTED env that enables admin actions with impersonation: the service gets the admin listener's port and FORGE_ADMIN_* env, its keys, issuer and audience as optional managed secrets the control plane writes (RELIANT_ADMIN_*); no Secret is delivered to a cluster.
"""
# kcl-args: env="prod" forge_admin_serves="{\"binary\":\"acme\",\"commands\":[[\"server\"]]}"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    admin_actions = forge.AdminActions {enabled = True, impersonation = True}
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/acme", build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"], ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = forge.OnHosted {}}
    ]
})
