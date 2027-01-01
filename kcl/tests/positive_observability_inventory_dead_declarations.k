"""Inventory declarations that validated before nested lists and ship
nothing (a field or list path into a list the declaration or every row
ships, a field naming or holding a declared list, one list path declared
twice) still render, exactly as declared: semver at major 1. forge env
render warns for each from output.kubernetes_inventories
(internal/cli TestKubernetesInventoryDeadDeclarationWarns,
pkg/deploy TestInventoryDeadDeclarationsWarn)."""
import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gpu", namespace = "acme-prod"}
_objects = [
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "clusterqueues"
        fields = ["status.flavorsUsage.resources", "status.flavorsUsage", "status.usage"]
        lists = [
            forge.InventoryList {path = "status.flavorsUsage", fields = ["name"]}
            forge.InventoryList {path = "status.flavorsUsage.resources", fields = ["name"], max = 4}
            forge.InventoryList {path = "status.usage.flavors", fields = ["name"]}
        ]
    }
    forge.InventoryObject {
        group = "batch", resource = "jobs"
        fields = ["spec.template.spec.containers.image"]
        lists = [
            forge.InventoryList {path = "status.conditions.x", fields = ["a"], max = 1}
            forge.InventoryList {path = "status.x", fields = ["a"], max = 1}
            forge.InventoryList {path = "status.x", fields = ["b"], max = 1}
        ]
    }
]
_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = _objects}}
    }
    workloads = [fw.Workload {name = "trainer", image = "registry.example.com/acme/trainer:1", ports = [fw.Port {name = "http", port = 8080}], runtime = forge.OnCluster {target = _gpu}}]
})
_inv = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec.kubernetesInventory

assert_rendered_as_declared = [o.resource for o in _inv.objects] == ["clusterqueues", "jobs"] and _inv.objects[0].fields == ["status.flavorsUsage.resources", "status.flavorsUsage", "status.usage"] and [l.path for l in _inv.objects[1].lists] == ["status.conditions.x", "status.x", "status.x"]
assert_checked_by_env_render = _out.kubernetes_inventories == [_inv]
