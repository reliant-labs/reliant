"""KubernetesInventory.objects: further resources (CRDs included) on the
agent record, exactly as pkg/deploy decodes them
(TestKubernetesInventoryObjectsDecodeTheRenderedRecord). Without objects
the record has no `objects` key, so it renders as before."""
import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gpu", namespace = "acme-prod"}
_bundle = lambda inv: forge.KubernetesInventory -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        observability = forge.Observability {
            destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
            agent = forge.ObservabilityAgent {kubernetes_inventory = inv}
        }
        workloads = [
            fw.Workload {name = "trainer", image = "registry.example.com/acme/trainer:1", ports = [fw.Port {name = "http", port = 8080}], runtime = forge.OnCluster {target = _gpu}}
        ]
    })
}
_inv = lambda out: any -> any {
    [m for m in out.manifests if m.kind == "ObservabilityAgent"][0].spec.kubernetesInventory
}

assert_no_objects_key = "objects" not in _inv(_bundle(forge.KubernetesInventory {}))

_on = _inv(_bundle(forge.KubernetesInventory {objects = [
    forge.InventoryObject {
        group = "batch", resource = "jobs", mode = "pull", interval = "60s", namespaces = ["ml"], label_selector = "a"
        fields = ["status.active"], labels = ["l"]
        lists = [forge.InventoryList {path = "metadata.ownerReferences", fields = ["uid"], max = 4}]
    }
    forge.InventoryObject {
        resource = "pods", label_selector = "jobset.sigs.k8s.io/jobset-name"
        lists = [forge.InventoryList {path = "status.containerStatuses", fields = ["name", "state.terminated.reason", "lastState.terminated.exitCode"]}]
    }
]}))
assert_jobs = _on.objects[0] == {"group": "batch", "resource": "jobs", "mode": "pull", "interval": "60s", "namespaces": ["ml"], "labelSelector": "a", "fields": ["status.active"], "labels": ["l"], "lists": [{"path": "metadata.ownerReferences", "fields": ["uid"], "max": 4}]}
assert_pods = _on.objects[1] == {"group": "", "resource": "pods", "mode": "watch", "labelSelector": "jobset.sigs.k8s.io/jobset-name", "lists": [{"path": "status.containerStatuses", "fields": ["name", "state.terminated.reason", "lastState.terminated.exitCode"], "max": 8}]}

# Nested lists ride on the record, each level with its own path, fields and
# max; a list without nested lists has no `lists` key.
_nested = _inv(_bundle(forge.KubernetesInventory {objects = [
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "clusterqueues"
        lists = [forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], lists = [
            forge.InventoryList {path = "resources", fields = ["name", "total"], max = 4}
        ]}]
    }
]}))
assert_nested = _nested.objects[0].lists == [{"path": "status.flavorsUsage", "fields": ["name"], "max": 8, "lists": [{"path": "resources", "fields": ["name", "total"], "max": 4}]}]
