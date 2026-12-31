"""
Positive test — the env's control plane is one the author runs
(ControlPlane.endpoint), whose secret policy forge does not know: it may let
the identity reconciler read any name. A declaration that rendered and
converged there before the names were reserved keeps rendering unchanged: an
input outside RELIANT_IDENTITY_, and one inside an identity's own output
names. forge env render warns about both (pkg/release.IdentityInputWarnings).
On Reliant Cloud both are refused (negative_identity_input_*.k).
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://forge.acme.test"}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        name = "input"
        social = [
            forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "GOOGLE_CLIENT_SECRET"}}
            forge.IdentityGitHub {client_id = forge.ManagedSecret {name = "GITHUB_CLIENT_ID"}, client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"}}
        ]
        smtp = forge.IdentitySMTP {host = "smtp.acme.test", user = "postmaster", sender = "no-reply@acme.test", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})

_social = {s.type: s for s in output.identity.social}
assert_hosted_runtime = output.identity.runtime == "hosted"
assert_social_names_kept = _social["google"].client_secret_secret == "GOOGLE_CLIENT_SECRET" and _social["github"].client_id_secret == "GITHUB_CLIENT_ID"
assert_name_inside_outputs_kept = _social["github"].client_secret_secret == "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"
assert_smtp_name_kept = output.identity.smtp.password_secret == "SMTP_PASSWORD"
