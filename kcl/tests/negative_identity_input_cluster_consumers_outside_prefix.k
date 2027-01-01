"""
Negative test — the identity is HOSTED (the default runtime) while its
consumers run on a cluster the author operates. The cluster changes where the
outputs are delivered, not where the inputs are read: the control plane's
reconciler still reads the client secret from the env's managed secrets, so a
name outside RELIANT_IDENTITY_ is refused here too.
"""

# expect: Bundle.identity.social[github].client_secret is the managed secret 'GITHUB_CLIENT_SECRET'
# expect: Name it RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", connected_cluster = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    cluster_target = _prod
    identity = forge.ManagedIdentity {
        social = [forge.IdentityGitHub {client_id = "Iv1.abc", client_secret = forge.ManagedSecret {name = "GITHUB_CLIENT_SECRET"}}]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}]
})
