"""
Negative test — a host-run identity whose IdentityOnHost.mail and email.sender name different Mailpits.
"""

# expect: names mail 'mail-a', but its email.sender 'mail' is on a different Mailpit

# kcl-args: env="dev"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local"
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = forge.EmailOnMailpit {infra = "mail-b"}}]
    infra = [
        forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
        forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
        forge.HostInfra {name = "mail-a", engine = "mailpit", port = 1125}
        forge.HostInfra {name = "mail-b", engine = "mailpit", port = 1126}
    ]
    identity = forge.ManagedIdentity {
        runtime = forge.IdentityOnHost {infra = "idp", mail = "mail-a"}
        email = forge.IdentityEmail {sender = "mail"}
    }
    workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}]
})
