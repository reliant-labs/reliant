"""
Negative test — a HOSTED identity's bring-your-own SMTP relay reads its
password from a managed secret named outside RELIANT_IDENTITY_, on Reliant
Cloud, whose reconciler cannot read it.
"""

# expect: Bundle.identity.smtp.password is the managed secret 'SMTP_PASSWORD'
# expect: Name it RELIANT_IDENTITY_INPUT_SMTP_PASSWORD

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        smtp = forge.IdentitySMTP {host = "smtp.acme.test", user = "postmaster", sender = "no-reply@acme.test", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
