"""
Negative test — a HOSTED identity names its Google client secret outside
RELIANT_IDENTITY_. The control plane's identity reconciler may read only
names under RELIANT_IDENTITY_, so the read is denied and the whole identity
fails to converge (control-plane#5779). Refused at render, naming the reserved
name to use instead.
"""

# expect: Bundle.identity.social[google].client_secret is the managed secret 'GOOGLE_CLIENT_SECRET'
# expect: Name it RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET
# expect: forge secret set --env <env> RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "GOOGLE_CLIENT_SECRET"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
