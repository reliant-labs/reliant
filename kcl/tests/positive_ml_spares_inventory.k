"""Positive test — a stack declaring a Kueue forge.Spares on a cluster whose
agent ships a KubernetesInventory adds a pods InventoryObject selecting
forge.dev/spare=true, with spec.nodeName and the forge.dev/spare label, so
control-plane's accel-idle skips the placeholders exactly (control-plane#4867).
Declared objects keep their order and come first; a pods object the
inventory declares itself wins; a cluster without a Kueue spare, or an
inventory with no spares at all, renders as before.
"""
import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gpu", namespace = "acme-prod"}
_jobs = forge.InventoryObject {group = "batch", resource = "jobs", fields = ["status.active"]}
_stack = lambda spares: [any] -> any {
    forge.MLStack {
        cluster = _gpu
        accelerators = [forge.Accelerators {vendor = "nvidia"}]
        queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
        spares = spares
    }
}
_render = lambda objects: [any], stacks: [any] -> any {
    forge.render(forge.Bundle {
        project = "acme", env = "prod"
        observability = forge.Observability {
            destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
            agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = objects}}
        }
        ml_stacks = stacks
        workloads = [fw.Workload {name = "trainer", image = "registry.example.com/acme/trainer:1", ports = [fw.Port {name = "http", port = 8080}], runtime = forge.OnCluster {target = _gpu}}]
    })
}
_inv = lambda out: any -> any { [m for m in out.manifests if m.kind == "ObservabilityAgent"][0].spec.kubernetesInventory }

_kueue = _inv(_render([_jobs], [_stack([forge.Spares {queue = "research", nodes = 1, gpus_per_node = 8}])]))
_mine = _inv(_render([forge.InventoryObject {resource = "pods", fields = ["status.phase"]}], [_stack([forge.Spares {queue = "research", nodes = 1, gpus_per_node = 8}])]))
_standby = _inv(_render([_jobs], [_stack([forge.Spares {standby_selector = {"pool" = "spare"}, nodes = 1}])]))
_none = _inv(_render([_jobs], [_stack([])]))
_bare = _inv(_render([_jobs], []))

assert_spare_pods_added = [o.resource for o in _kueue.objects] == ["jobs", "pods"] \
    and _kueue.objects[1] == {"group": "", "resource": "pods", "mode": "watch", "labelSelector": "forge.dev/spare=true", "fields": ["spec.nodeName"], "labels": ["forge.dev/spare"]}
assert_declared_pods_win = [o.resource for o in _mine.objects] == ["pods"] and _mine.objects[0].fields == ["status.phase"]
assert_standby_adds_nothing = _standby == _bare
assert_no_spares_adds_nothing = _none == _bare
