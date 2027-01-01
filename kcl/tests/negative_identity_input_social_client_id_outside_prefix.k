"""
Negative test — a HOSTED identity reads its GitHub client id from a managed
secret named outside RELIANT_IDENTITY_. A secret client id is an input like
the client secret: the reconciler cannot read it, so it is refused at render.
"""

# expect: Bundle.identity.social[github].client_id is the managed secret 'GITHUB_CLIENT_ID'
# expect: Name it RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_ID

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [forge.IdentityGitHub {client_id = forge.ManagedSecret {name = "GITHUB_CLIENT_ID"}, client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
