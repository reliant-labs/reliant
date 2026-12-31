"""
Positive test — a HOST-RUN identity (forge.IdentityOnHost, the dev loop)
reads its inputs from the env's own secret store, not through the control
plane, so any name renders: the reserved RELIANT_IDENTITY_INPUT_ prefix binds
only a hosted identity. Using it here too lets one declaration serve every
env, but nothing requires it.
"""
# kcl-args: env="dev"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local"
    infra = [
        forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
        forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
    ]
    identity = forge.ManagedIdentity {
        runtime = forge.IdentityOnHost {infra = "idp"}
        social = [
            forge.IdentityGoogle {client_id = "dev.apps.googleusercontent.com", client_secret = forge.ManagedSecret {name = "GOOGLE_CLIENT_SECRET"}}
            forge.IdentityGitHub {client_id = forge.ManagedSecret {name = "GITHUB_CLIENT_ID"}, client_secret = forge.ManagedSecret {name = "GITHUB_CLIENT_SECRET"}}
        ]
        smtp = forge.IdentitySMTP {host = "smtp.acme.test", sender = "no-reply@acme.test", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}
    }
    workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}]
})

_social = {s.type: s for s in output.identity.social}
assert_host_runtime = output.identity.runtime == "host"
assert_any_social_name = _social["google"].client_secret_secret == "GOOGLE_CLIENT_SECRET" and _social["github"].client_id_secret == "GITHUB_CLIENT_ID"
assert_any_smtp_name = output.identity.smtp.password_secret == "SMTP_PASSWORD"
