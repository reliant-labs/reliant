"""
Negative test — forge.Spares: a Kueue Install whose integrations leave out
pod and deployment (the TestedCharts row's values) cannot admit the
placeholder Deployment.
"""

# expect: without "pod" and "deployment"

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        accelerators = [forge.Accelerators {vendor = "nvidia"}]
        queue = forge.Install {kind = "kueue", chart = forge.HelmChart {
            name = "kueue", oci = "oci://registry.k8s.io/kueue/charts/kueue", version = "0.21.0", namespace = "kueue-system"
            values = {managerConfig = {mode = "structured", structuredOverrides = {integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset"]}}}}
        }}
        spares = [forge.Spares {queue = "q", nodes = 1, gpus_per_node = 8}]
    }]
})
