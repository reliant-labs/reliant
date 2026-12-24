"""
Negative test — naming Reliant Cloud's endpoint explicitly, with a trailing
slash, is still Reliant Cloud: the refusal follows the endpoint, not whether
it was left at its default.
"""

# expect: Bundle.identity.smtp.password is the managed secret 'SMTP_PASSWORD', which Reliant Cloud cannot read
# expect: Name it RELIANT_IDENTITY_INPUT_SMTP_PASSWORD

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://admin.reliantapi.com/"}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        smtp = forge.IdentitySMTP {host = "smtp.acme.test", user = "postmaster", sender = "no-reply@acme.test", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
