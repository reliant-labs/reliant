"""
Identity SMTP's legacy shape cannot represent TLS modes. Refuse both
submission modes rather than silently configuring a different transport.
"""
# kcl-args: tls="starttls" | tls="implicit"
# expect: email.sender 'mail' is on forge.EmailOnSMTP with tls =
# expect: which the identity SMTP shape cannot represent

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}
output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    emails = [forge.Email {
        name = "mail"
        domain = "mail.acme.com"
        runtime = forge.EmailOnSMTP {
            host = "smtp.acme.com"
            tls = option("tls")
            username = "u"
            password = forge.ManagedSecret {name = "SMTP_PASSWORD"}
        }
    }]
    identity = forge.ManagedIdentity {email = forge.IdentityEmail {sender = "mail"}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
    cluster_target = _prod
})
