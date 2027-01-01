"""
Negative test — a workload on a cluster cannot read a hosted Email: its
credential Secret only exists in the control plane's namespace.
"""

# expect: forge.EmailRef 'mail' is on forge.OnHosted, whose credential only exists in the control plane's namespace
# expect: cluster runtime

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = forge.OnHosted {}}]
    workloads = [fw.Workload {
        name = "worker"
        kind = "worker"
        image = _img
        env = forge.email_env("MAIL", "mail")
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}}
    }]
})
