"""
Negative test — a hosted instance cannot send through the env's Mailpit, which listens on this machine.
"""

# expect: email.sender 'mail' is on forge.EmailOnMailpit
# expect: which a hosted instance cannot reach

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = forge.EmailOnMailpit {}}]
    infra = [forge.HostInfra {name = "mail", engine = "mailpit", port = 1125}]
    identity = forge.ManagedIdentity {email = forge.IdentityEmail {sender = "mail"}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
    cluster_target = _prod
})
