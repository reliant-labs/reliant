"""
Negative test — user_id_format is "" or "uuid".
"""

# expect: user_id_format 'snowflake' must be "" (the identity provider chooses) or "uuid"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "member"}], signup = "open", user_id_format = "snowflake"}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
