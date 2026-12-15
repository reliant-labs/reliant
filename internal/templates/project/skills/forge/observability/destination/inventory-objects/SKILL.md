---
name: observability/destination/inventory-objects
description: Extend `forge.KubernetesInventory` with more resources, CRDs included — `objects = [forge.InventoryObject {group, resource, mode, interval, namespaces, label_selector, fields, labels, lists}]`, each shipping its own field allowlist on its own rows; nested list fields; the ClusterRole it adds; what is refused (env, args, command, annotations, messages, whole pod templates); declare a CRD only where its add-on runs.
---

# Kubernetes inventory: more objects

Any other resource, CRDs included, is one `forge.InventoryObject` away. Each ships the global allowlist of `observability/destination` plus its own `fields` (dotted paths), `labels` and `lists` (each element projected onto its fields, nested paths allowed, the first `max`; lists nest), on its own rows only (`k8s.resource.name` = its `resource`):

```kcl
kubernetes_inventory = forge.KubernetesInventory {
    objects = [
        forge.InventoryObject {
            group = "batch", resource = "jobs"            # mode = "watch" (default) or "pull" with interval
            label_selector = "jobset.sigs.k8s.io/jobset-name"   # optional; namespaces = [...] too
            fields = ["status.startTime", "status.completionTime", "status.active", "status.failed"]
            labels = ["jobset.sigs.k8s.io/restart-attempt"]
            lists = [forge.InventoryList {path = "metadata.ownerReferences", fields = ["kind", "name", "uid"], max = 4}]
        }
        forge.InventoryObject {
            resource = "pods", label_selector = "jobset.sigs.k8s.io/jobset-name"   # group "" = core
            fields = ["spec.nodeName", "status.phase"]
            lists = [forge.InventoryList {path = "status.containerStatuses", fields = ["name", "imageID", "state.terminated.reason", "state.terminated.exitCode"]}]
        }
    ]
}
```

- **Declare a CRD only where it is served.** k8sobjects fails at startup on a resource the API server does not serve, so a CRD-backed object (Kueue `workloads`, JobSet `jobsets`, Trainer `trainjobs`) belongs only on clusters whose add-on is installed or adopted; a `forge.NodeAgent`'s own `kubernetes_inventory` scopes it to one cluster. The training set is in `deploy/ml-stack`.
- **Lists nest.** A list inside each element is declared under that list's own `lists`, its path relative to the element, its `max` its own: `forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], max = 8, lists = [forge.InventoryList {path = "resources", fields = ["name", "total"], max = 4}]}`. Maxes multiply (8 x 4 = 32 elements), at most 64 in all and 3 lists deep: the config grows with that product. A list never ships as a field. A path into a declared list ships nothing: refused where a list nests lists, and a `forge env render` warning naming where to declare it otherwise (it still renders). A field whose live value turns out to be a list is dropped, since no declaration says so.
- **A Node ships more labels than other rows:** its pool, capacity-type, instance-type and topology labels (GKE, EKS, Karpenter, AKS, run.ai), GKE's accelerator labels and every `nvidia.com/`, `amd.com/` and `beta.amd.com/` label (GPU feature discovery, MIG state, driver versions). More keys: `KubernetesInventory.node_labels = ["acme.io/rack"]`. A Node's other labels never ship.
- **The ClusterRole grows by exactly each declared group/resource**, get/list/watch only.
- **Refused, failing closed:** a path through `env`, `envFrom`, `args`, `command`, `annotations`, `message`, `note`, `managedFields` or Secret/ConfigMap `data`; a field copying a whole `spec`, `status`, `metadata`, pod `template`, `jobTemplate`, container list, `containerStatuses`, container `state`/`lastState`/`terminated`/`waiting`, `labels`, `conditions` or `ownerReferences` (name its leaves, or declare a list); a built-in resource; one resource twice; a pull `interval` that is not a duration. `status.conditions` (with `lastTransitionTime`) already ships for every row.
- **What a field copies is sanitized too.** A field (or list field) whose value is a map ships flattened to dotted keys with every key through one of the refused keys deleted, however deep, so a CRD field holding a pod template or a message never leaks it; a quantity map ships unchanged. A list never ships as a field: declare it under `lists`.
