"""
Negative test — an identity named `input` writes its outputs under
RELIANT_IDENTITY_INPUT_* (RELIANT_IDENTITY_<NAME>_<KEY>), and the control
plane deletes everything under that prefix when the identity is removed. The
`users` identity's client secret, named under the reserved input prefix, sits
inside it, so removing `input` would delete it. The name `input` alone is
legal (positive_identity_input_named_input.k); the two together are refused.
"""

# expect: Bundle.identities[users].social[google].client_secret is the managed secret 'RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET'
# expect: inside the names identity 'input' writes its outputs under (RELIANT_IDENTITY_INPUT_*)
# expect: Rename identity 'input'

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identities = [
        forge.ManagedIdentity {
            name = "input"
            applications = [forge.IdentityApplication {name = "console", workload = "admin"}]
            consumers = [forge.IdentityConsumer {workload = "admin"}]
        }
        forge.ManagedIdentity {
            name = "users"
            applications = [forge.IdentityApplication {name = "app", workload = "api"}]
            consumers = [forge.IdentityConsumer {workload = "api"}]
            social = [forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"}}]
        }
    ]
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}
        fw.Workload {name = "admin", image = "ghcr.io/acme/admin", runtime = forge.OnHosted {}}
    ]
})
