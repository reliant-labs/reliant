"""
render contract — a forge.MLStack adopting Kueue that declares a Kueue
spare (with prepull, as an image volume) and a standby spare. The Kueue
spare renders the forge-ml-spare WorkloadPriorityClass and PriorityClass
and the Deployment forge-ml-spare-h100-research in `manifests`; both land
in `ml_spares` (docs/proposals/ml-remediation.md §5).
"""
# kcl-args: env="prod"

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        accelerators = [forge.Accelerators {vendor = "nvidia", node_selector = {"cloud.google.com/gke-accelerator" = "nvidia-h100-80gb"}}]
        queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
        spares = [
            forge.Spares {
                queue = "h100-research", queue_namespace = "research", nodes = 2, gpus_per_node = 8
                prepull = True, image = "us-docker.pkg.dev/acme/train/train@sha256:0d8f3bb3c5b9e5a1c1b3a0f4c2d6e8f0a1b2c3d4e5f60718293a4b5c6d7e8f90"
            }
            forge.Spares {standby_selector = {"acme.dev/pool" = "h100-standby"}, nodes = 1}
        ]
    }]
})
