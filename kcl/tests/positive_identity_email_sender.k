"""
Positive test — ManagedIdentity.email.sender: the identity's mail is sent as
a forge.Email of the same Bundle.

  1. a local instance with a plaintext loopback forge.EmailOnSMTP is that relay: the
     shape's `smtp` block (host, port, literal user, the password's store
     name, sender = <from_local>@<domain>), with no email.from_local (smtp's
     sender is the From) and the sender's display name and reply-to;
  2. the identity's own from_name, from_local and reply_to win over the
     sender's;
  3. a host-run instance with a sender on forge.EmailOnMailpit sends to THAT
     Mailpit (dev_mail), which counts as mail for open signup and magic
     links;
  4. no sender: the shape is unchanged (no smtp, the default from_local, no
     sender key).
"""

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}
_smtp = forge.EmailOnSMTP {host = "localhost", port = 1025, tls = "none", username = "acme-user", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}
MAIL = forge.Email {name = "mail", domain = "mail.acme.com", from_name = "Acme", from_local = "hello", reply_to = "support@acme.com"}

_bundle = lambda email: forge.IdentityEmail -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "dev" if email.sender else "prod"
        lifecycle = "local" if email.sender else Undefined
        control_plane = forge.ControlPlane {}
        infra = [
            forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
            forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
        ] if email.sender else []
        emails = [MAIL | {runtime = _smtp}]
        identity = forge.ManagedIdentity {
            email = email
            methods = ["password", "magic_link"]
            runtime = forge.IdentityOnHost {infra = "idp"} if email.sender else forge.OnHosted {}
        }
        workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}] if email.sender else [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
        cluster_target = _prod if not email.sender else Undefined
    })
}

# 1. A sender on SMTP.
_smtp_id = _bundle(forge.IdentityEmail {sender = "mail"}).identity
# 2. The identity's own addressing wins.
_own_id = _bundle(forge.IdentityEmail {sender = "mail", from_name = "Acme Sign-in", from_local = "signin", reply_to = "help@acme.com"}).identity
# 4. No sender.
_plain_id = _bundle(forge.IdentityEmail {}).identity

# 3. Dev: a host-run instance on the second of two Mailpits.
_dev = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local"
    emails = [MAIL | {runtime = forge.EmailOnMailpit {infra = "mail-b"}}]
    infra = [
        forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
        forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
        forge.HostInfra {name = "mail-a", engine = "mailpit", port = 1125}
        forge.HostInfra {name = "mail-b", engine = "mailpit", port = 1126}
    ]
    identity = forge.ManagedIdentity {
        runtime = forge.IdentityOnHost {infra = "idp"}
        methods = ["magic_link"]
        email = forge.IdentityEmail {sender = "mail"}
    }
    workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}]
})

# 1.
assert_smtp_lowered = _smtp_id.smtp == {"host": "localhost", "port": 1025, "user": "acme-user", "sender": "hello@mail.acme.com", "password_secret": "SMTP_PASSWORD"}
assert_smtp_email = _smtp_id.email == {"delivery": "platform", "from_name": "Acme", "from_local": None, "reply_to": "support@acme.com"}
# 2.
assert_own_sender = _own_id.smtp.sender == "signin@mail.acme.com"
assert_own_email = _own_id.email.from_name == "Acme Sign-in" and _own_id.email.reply_to == "help@acme.com"
# 3.
assert_dev_mail = _dev.identity.dev_mail == "mail-b" and not _dev.identity.smtp
assert_dev_from_local = _dev.identity.email.from_local == "hello" and "sender" not in _dev.identity.email
# 4.
assert_plain = not _plain_id.smtp and _plain_id.email == {"delivery": "platform", "from_name": None, "from_local": "no-reply", "reply_to": None}
