"""
Negative test — a hosted identity reads its Apple key under the reserved prefix only.
"""

# expect: social[apple].private_key is the managed secret

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [forge.IdentityApple {client_id = "com.acme.web", team_id = "ABCDE12345", key_id = "FGHIJ67890", private_key = forge.ManagedSecret {name = "APPLE_PRIVATE_KEY"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
