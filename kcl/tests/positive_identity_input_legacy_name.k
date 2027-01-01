"""
Positive test — a HOSTED identity's input named under RELIANT_IDENTITY_ but
outside the reserved RELIANT_IDENTITY_INPUT_ (a name chosen before the prefix
was reserved). The control plane reads it, so it renders as it always did:
forge env render warns and names RELIANT_IDENTITY_INPUT_CANARY_GOOGLE_SECRET
(pkg/release.IdentityInputWarnings), and nothing is refused.
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_CANARY_GOOGLE_SECRET"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})

assert_legacy_name_recorded_as_is = output.identity.social[0].client_secret_secret == "RELIANT_IDENTITY_CANARY_GOOGLE_SECRET"
