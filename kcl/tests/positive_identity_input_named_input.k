"""
Positive test — an identity may be named `input` (it writes its outputs under
RELIANT_IDENTITY_INPUT_*). The name alone conflicts with nothing: only an
input of the env named under that prefix would be deleted with the identity's
outputs (negative_identity_input_inside_identity_named_input.k). Here the
other identity's input is named outside it, and an identity named
`input-github` takes an input that its outputs (RELIANT_IDENTITY_INPUT_GITHUB_*)
do not cover.
"""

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
            social = [forge.IdentityGitHub {client_id = "Iv1.abc", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_OPS_GITHUB_CLIENT_SECRET"}}]
        }
        forge.ManagedIdentity {
            name = "input-github"
            applications = [forge.IdentityApplication {name = "app", workload = "api"}]
            consumers = [forge.IdentityConsumer {workload = "api"}]
            social = [forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_OPS_GOOGLE_CLIENT_SECRET"}}]
        }
    ]
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}
        fw.Workload {name = "admin", image = "ghcr.io/acme/admin", runtime = forge.OnHosted {}}
    ]
})

_ids = {i.name: i for i in output.identities}
assert_identity_named_input_renders = _ids["input"].social[0].client_secret_secret == "RELIANT_IDENTITY_OPS_GITHUB_CLIENT_SECRET"
assert_its_outputs_are_under_its_name = all n in _ids["input"].managed_secrets { n.startswith("RELIANT_IDENTITY_INPUT_") }
