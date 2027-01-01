"""
Negative test — an Apple team id is ten characters.
"""

# expect: IdentityApple.team_id 'team' must be the 10-character Apple Developer Team ID

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [forge.IdentityApple {client_id = "com.acme.web", team_id = "team", key_id = "FGHIJ67890", private_key = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_APPLE_PRIVATE_KEY"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
