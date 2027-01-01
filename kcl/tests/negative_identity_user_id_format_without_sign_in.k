"""
Negative test — user_id_format reaches the login broker in the login policy,
so an identity that declares no sign-in (signup, methods or social) cannot
carry it.
"""

# expect: user_id_format is set but the identity declares no sign-in

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "member"}], user_id_format = "uuid"}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
