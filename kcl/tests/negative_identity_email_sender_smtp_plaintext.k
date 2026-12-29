"""
Negative test — a ManagedIdentity.email.sender on forge.EmailOnSMTP lowers to the identity's smtp block, so it takes what smtp takes (plaintext).
"""

# expect: email.sender 'mail' is on forge.EmailOnSMTP
# expect: with tls = "none", a server on this machine that a hosted instance cannot reach

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = forge.EmailOnSMTP {host = "localhost", port = 1025, tls = "none", username = "u", password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}}]
    identity = forge.ManagedIdentity {email = forge.IdentityEmail {sender = "mail"}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
    cluster_target = _prod
})
