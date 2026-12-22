"""
Positive test — ManagedIdentity.email.sender on a forge.Email on
forge.OnHosted: a hosted instance's shape names the sender and its declared
domain (email.sender), keeps platform delivery and its own from_local, and
has no smtp. The control plane resolves the live sending domain.
"""

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}

_render = lambda email: forge.IdentityEmail -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        control_plane = forge.ControlPlane {}
        emails = [
            forge.Email {name = "mail", domain = "mail.acme.com", from_name = "Acme", from_local = "hello"}
            forge.Email {name = "fallback"}
        ]
        identity = forge.ManagedIdentity {email = email}
        workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
        cluster_target = _prod
    }).identity
}

_users = _render(forge.IdentityEmail {sender = "mail"})
_staff = _render(forge.IdentityEmail {sender = "fallback", from_local = "staff"})

assert_sender = _users.email == {"delivery": "platform", "from_name": "Acme", "from_local": "hello", "reply_to": None, "sender": {"name": "mail", "domain": "mail.acme.com"}}
assert_no_smtp = not _users.smtp
assert_fallback = _staff.email.sender == {"name": "fallback", "domain": None} and _staff.email.from_local == "staff"
