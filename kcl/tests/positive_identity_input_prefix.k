"""
Positive test — a HOSTED identity names every input (the Google client
secret, GitHub's secret client id and client secret, the SMTP password) under
the reserved RELIANT_IDENTITY_INPUT_ prefix: the names the control plane's
identity reconciler can read, and that no identity's outputs reach. The shape
records them as they are, and no workload is handed one.
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [
            forge.IdentityGoogle {client_id = "1234.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"}}
            forge.IdentityGitHub {client_id = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_ID"}, client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"}}
        ]
        smtp = forge.IdentitySMTP {host = "smtp.acme.test", user = "postmaster", sender = "no-reply@acme.test", password = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_SMTP_PASSWORD"}}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})

_id = output.identity
_social = {s.type: s for s in _id.social}
_env = {e.name: e for e in {w.name: w for w in output.workloads}["api"].spec.env}

assert_google_secret_recorded = _social["google"].client_secret_secret == "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"
assert_github_secrets_recorded = _social["github"].client_id_secret == "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_ID" and _social["github"].client_secret_secret == "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"
assert_smtp_password_recorded = _id.smtp.password_secret == "RELIANT_IDENTITY_INPUT_SMTP_PASSWORD"
# The inputs are not outputs: managed_secrets lists only what the control
# plane writes for hosted consumers, all under the identity's own prefix.
assert_inputs_are_not_outputs = all n in _id.managed_secrets { n.startswith("RELIANT_IDENTITY_IDENTITY_") }
assert_no_workload_reads_an_input = all k, e in _env { not e.managedSecret or not e.managedSecret.name.startswith("RELIANT_IDENTITY_INPUT_") }
