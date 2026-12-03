"""
Negative test — a ManagedIdentity.email.sender on forge.EmailOnSMTP lowers to the identity's smtp block, so it takes what smtp takes (managed_username).
"""

# expect: email.sender 'mail' is on forge.EmailOnSMTP
# expect: an identity's SMTP username is a literal

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = forge.EmailOnSMTP {host = "smtp.postmarkapp.com", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}, username = forge.ManagedSecret {name = "SMTP_USERNAME"}}}]
    identity = forge.ManagedIdentity {email = forge.IdentityEmail {sender = "mail"}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
    cluster_target = _prod
})
