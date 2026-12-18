"""
Negative test — a host-run identity cannot send through a hosted forge.Email: the platform relay delivers only a hosted instance's mail.
"""

# expect: email.sender 'mail' is on forge.OnHosted, which delivers a hosted instance's mail

# kcl-args: env="dev"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local"
    control_plane = forge.ControlPlane {}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com"}]
    infra = [
        forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
        forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
    ]
    identity = forge.ManagedIdentity {
        runtime = forge.IdentityOnHost {infra = "idp"}
        email = forge.IdentityEmail {sender = "mail"}
    }
    workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}]
})
