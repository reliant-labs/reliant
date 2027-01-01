"""
Positive test — forge.Spares (docs/proposals/ml-remediation.md §5). A Kueue
spare renders the forge-ml-spare WorkloadPriorityClass (v1beta2, what Kueue
0.21.0 serves) and pod PriorityClass (lowest, preemptionPolicy Never) once
per cluster, and a Deployment forge-ml-spare-<queue> of `nodes` replicas
that holds a whole node each; with prepull, the image mounts as an image
volume, or with image_volume = False pulls in an init container running
`true`. A standby spare renders nothing onto the cluster. Both land in
output.ml_spares with every key. An installed Kueue qualifies as well as an
adopted one; a priority_class of the team's own drops forge's PriorityClass.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_tpu = forge.ClusterTarget {cluster = "gke_acme_a100", namespace = "forge-ml"}
_img = "acme/train@sha256:0d8f3bb3c5b9e5a1c1b3a0f4c2d6e8f0a1b2c3d4e5f60718293a4b5c6d7e8f90"

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [
        forge.MLStack {
            cluster = _gpu
            accelerators = [forge.Accelerators {vendor = "nvidia", node_selector = {"pool" = "h100"}}]
            queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
            spares = [
                forge.Spares {queue = "research", nodes = 2, gpus_per_node = 8, prepull = True, image = _img}
                forge.Spares {queue = "batch", queue_namespace = "batch", nodes = 1, gpus_per_node = 8, prepull = True, image = _img, image_volume = False}
                forge.Spares {standby_selector = {"pool" = "h100-standby"}, nodes = 1}
            ]
        }
        forge.MLStack {
            cluster = _tpu
            accelerators = [forge.Accelerators {vendor = "nvidia"}]
            queue = forge.Install {kind = "kueue", chart = forge.HelmChart {
                name = "kueue", oci = "oci://registry.k8s.io/kueue/charts/kueue", version = "0.21.0", namespace = "kueue-system"
                values = {managerConfig = {mode = "structured", structuredOverrides = {integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "pod", "deployment"]}}}}
            }}
            spares = [forge.Spares {queue = "a100", nodes = 1, gpus_per_node = 4, priority_class = "team-lowest"}]
        }
    ]
})

_of = lambda kind: str -> [any] { [m for m in _out.manifests if m.kind == kind] }
_wpcs = _of("WorkloadPriorityClass")
_pcs = _of("PriorityClass")
_dep = {d.metadata.name: d for d in _of("Deployment") if d.metadata.labels["forge.dev/spare"] == "true"}
_r = _dep["forge-ml-spare-research"]
_rs = _r.spec.template.spec
_b = _dep["forge-ml-spare-batch"].spec.template.spec

assert_priority_classes = [w.metadata.labels["forge.dev/cluster"] for w in _wpcs] == ["gke_acme_h100", "gke_acme_a100"] \
    and all w in _wpcs { w.apiVersion == "kueue.x-k8s.io/v1beta2" and w.value == -1000000 and w.metadata.name == "forge-ml-spare" }
assert_pod_priority_class = [p.metadata.labels["forge.dev/cluster"] for p in _pcs if p.metadata.name == "forge-ml-spare"] == ["gke_acme_h100"] \
    and all p in _pcs { p.preemptionPolicy == "Never" and p.value == -1000000 and not p.globalDefault }
assert_one_deployment_per_kueue_spare = sorted([k for k, _ in _dep]) == ["forge-ml-spare-a100", "forge-ml-spare-batch", "forge-ml-spare-research"]
assert_queue_and_replicas = _r.spec.replicas == 2 and _r.metadata.namespace == "forge-ml" and _dep["forge-ml-spare-batch"].metadata.namespace == "batch" \
    and _r.spec.template.metadata.labels["kueue.x-k8s.io/queue-name"] == "research" and _r.metadata.labels["kueue.x-k8s.io/queue-name"] == "research" \
    and _r.spec.template.metadata.labels["kueue.x-k8s.io/priority-class"] == "forge-ml-spare"
assert_whole_node = _rs.containers[0].resources.requests["nvidia.com/gpu"] == "8" and _rs.containers[0].resources.limits["nvidia.com/gpu"] == "8" \
    and _rs.containers[0].image == "registry.k8s.io/pause:3.10" and _rs.nodeSelector == {"pool" = "h100"}
assert_one_per_node = _rs.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname" \
    and _rs.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels["forge.dev/spare"] == "true"
assert_spare_label = _r.spec.template.metadata.labels["forge.dev/spare"] == "true" and _rs.priorityClassName == "forge-ml-spare"
assert_image_volume = _rs.volumes[0].image.reference == _img and _rs.containers[0].volumeMounts[0].name == "prepull" and "initContainers" not in _rs
assert_init_fallback = _b.initContainers[0].image == _img and _b.initContainers[0].command == ["true"] and "volumes" not in _b
assert_init_restricted = _b.initContainers[0].securityContext == {
    runAsNonRoot = True
    runAsUser = 65535
    allowPrivilegeEscalation = False
    capabilities = {drop = ["ALL"]}
    seccompProfile = {type = "RuntimeDefault"}
}
assert_release_capacity_before_update = all _, d in _dep { d.spec.strategy == {type = "Recreate"} }
assert_own_priority_class = _dep["forge-ml-spare-a100"].spec.template.spec.priorityClassName == "team-lowest"
assert_new_namespace = len([m for m in _of("Namespace") if m.metadata.name == "batch"]) == 1
assert_output = _out.ml_spares == [
    {"cluster": "gke_acme_h100", "kind": "kueue", "queue": "research", "namespace": "forge-ml", "selector": {}, "nodes": 2, "prepull": True, "image": _img}
    {"cluster": "gke_acme_h100", "kind": "kueue", "queue": "batch", "namespace": "batch", "selector": {}, "nodes": 1, "prepull": True, "image": _img}
    {"cluster": "gke_acme_h100", "kind": "standby", "queue": "", "namespace": "", "selector": {"pool": "h100-standby"}, "nodes": 1, "prepull": False, "image": ""}
    {"cluster": "gke_acme_a100", "kind": "kueue", "queue": "a100", "namespace": "forge-ml", "selector": {}, "nodes": 1, "prepull": False, "image": ""}
]
