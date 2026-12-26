"""
Negative test — an identity named `input-google` writes its outputs under
RELIANT_IDENTITY_INPUT_GOOGLE_*, the very names its own Google client secret
was given. The control plane would delete the secret with the identity's
outputs when the identity is removed.
"""

# expect: Bundle.identity.social[google].client_secret is the managed secret 'RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET'
# expect: identity 'input-google' writes its outputs under (RELIANT_IDENTITY_INPUT_GOOGLE_*)

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        name = "input-google"
        social = [forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
