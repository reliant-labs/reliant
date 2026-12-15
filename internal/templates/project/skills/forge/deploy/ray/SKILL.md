---
name: deploy/ray
description: Early access — run Ray on a cluster you run with existing forge primitives only: KubeRay adopted (or a forge.Install of forge's tested chart, with the reason an adopt-only kind needs), Kueue optional and coexisting (it admits RayJobs and RayClusters; Ray schedules inside), the work as a raw RayJob or RayCluster in a release-stamped forge.Manifests group, the operator's metrics through a forge.Telemetry, and RayJobs and RayClusters on the Kubernetes inventory so Reliant's Training view shows them. Piecemeal: each piece works alone.
---

# Ray on a cluster you run (early access)

Use Ray for distributed Python (Ray Train, Ray Data, Tune) and for inference
pipelines whose stages scale independently. A **RayJob** creates a RayCluster,
runs one entrypoint on it and (with `shutdownAfterJobFinishes`) deletes it; a
**RayCluster** alone is a long-lived cluster you submit work to. forge has no
typed Ray kind: KubeRay is a `forge.Adopt` (or `forge.Install`) in a
`forge.MLStack` (`deploy/ml-stack`), and RayJobs and RayClusters are raw objects
in `forge.Manifests`.

**Kueue and Ray coexist.** Kueue decides who may run and when (quota, fair
share, preemption: it admits a whole RayJob or RayCluster); Ray decides how a
running program spreads its work. With Kueue, label the RayJob with its
LocalQueue; without it, leave the label off and the RayJob starts at once.

**Piecemeal.** KubeRay without Kueue, Kueue without Ray, the inventory without
either: each works alone (`deploy/training` for Kueue's TrainJobs).

## Tested versions

forge's tested-version table (`internal/mldiscover` `TestedCharts`; this example
uses exactly it):

| Add-on | `forge.HelmChart` | Values that matter |
| --- | --- | --- |
| KubeRay | repo `https://ray-project.github.io/kuberay-helm/`, chart `kuberay-operator` `1.8.0`, namespace `kuberay-system` | `webhooks.enabled = False` (they would need cert-manager); `metrics.enabled = True` with no ServiceMonitor (scrape it with the `forge.Telemetry` below). KubeRay publishes no OCI chart |
| Kueue | as in `deploy/training` | its frameworks include `ray.io/rayjob` and `ray.io/raycluster` |

**KubeRay is adopt-only by policy.** Where the cluster runs one, adopt it:
`forge.Adopt {kind = "kuberay"}`. An Install is refused unless its `reason`
says why forge, not the cluster's owner, runs it. It ships CRDs:
`delivery = "bootstrap"`, applied with `forge env deploy <env> --target
kuberay-operator` (before `--target kueue` when both are new, so Kueue finds
the Ray CRDs; Kueue also picks them up later, when they appear).

`forge ml discover` (`ml/discover`) adopts a running KubeRay. Where RayJobs or
RayClusters exist and no operator runs, finding `ray-operator-missing` proposes
the Install above, commented out, with a reason naming the finding.

## The template

```python
import forge

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}
_release = str(option("release_version")) if option("release_version") else "dev"
_ray_image = "rayproject/ray:2.52.0-py311-cpu"      # -gpu images for GPU workers

# In the env's forge.Bundle: ml_stacks = _ml_stacks, manifests = _manifests,
# observability = _obs (below).
_ml_stacks = [forge.MLStack {
    cluster = _gpu
    queue = forge.Install {
        kind = "kueue"
        chart = forge.HelmChart {
            name = "kueue", oci = "oci://registry.k8s.io/kueue/charts/kueue", version = "0.21.0", namespace = "kueue-system"
            values = {managerConfig = {mode = "structured", structuredOverrides = {
                integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "ray.io/rayjob", "ray.io/raycluster", "pod", "deployment"]}
                waitForPodsReady = {timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}
            }}}
        }
    }
    training = [forge.Install {
        kind = "kuberay"
        reason = "the research team's RayJobs need a KubeRay operator and this cluster runs none"
        chart = forge.HelmChart {
            name = "kuberay-operator", repo = "https://ray-project.github.io/kuberay-helm/", chart = "kuberay-operator", version = "1.8.0", namespace = "kuberay-system"
            values = {webhooks = {enabled = False}, metrics = {enabled = True, serviceMonitor = {enabled = False}}}
        }
    }]
}]

_ray_node = lambda name: str, requests: {str:str} -> any {
    {spec = {containers = [{
        name = name, image = _ray_image, resources = {requests = requests, limits = requests}
        env = [{name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}]
    }]}}
}

_manifests = [
    forge.Manifests {
        name = "ray-queues", cluster = "k3d-gpu", namespace = "ml"
        objects = [
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ResourceFlavor", metadata = {name = "default"}}
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ClusterQueue", metadata = {name = "ray"}, spec = {
                namespaceSelector = {}
                resourceGroups = [{coveredResources = ["cpu", "memory", "nvidia.com/gpu"], flavors = [{name = "default", resources = [
                    {name = "cpu", nominalQuota = "16"}, {name = "memory", nominalQuota = "64Gi"}, {name = "nvidia.com/gpu", nominalQuota = "4"}]}]}]
            }}
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "LocalQueue", metadata = {name = "team-ray"}, spec = {clusterQueue = "ray"}}
        ]
    }
    forge.Manifests {
        name = "ray-batch", cluster = "k3d-gpu", namespace = "ml"
        stamp_release = True          # app.kubernetes.io/version + forge.dev/release on the RayJob
        objects = [{
            apiVersion = "ray.io/v1", kind = "RayJob"
            metadata = {name = "embed-corpus", labels = {"kueue.x-k8s.io/queue-name" = "team-ray"}}   # omit: unqueued
            spec = {
                entrypoint = "python -c 'import ray; ray.init(); print(ray.cluster_resources())'"   # your script
                shutdownAfterJobFinishes = True       # Kueue requires it; the cluster goes when the job ends
                ttlSecondsAfterFinished = 300
                backoffLimit = 1                      # one retry, on a new RayCluster
                rayClusterSpec = {
                    rayVersion = "2.52.0"             # the image's Ray
                    headGroupSpec = {rayStartParams = {}, template = _ray_node("ray-head", {cpu = "1", memory = "2Gi"})}
                    workerGroupSpecs = [{
                        groupName = "cpu", replicas = 2, minReplicas = 2, maxReplicas = 2, rayStartParams = {}
                        template = _ray_node("ray-worker", {cpu = "1", memory = "2Gi"})
                    }]
                }
            }
        }]
    }
]
```

- **GPU workers:** a `-gpu` image and `nvidia.com/gpu` in the worker
  container's requests and limits; Kueue counts them against the ClusterQueue.
- **Kueue's rules for a queued RayJob** (its `vrayjob.kb.io` webhook refuses
  the rest): `shutdownAfterJobFinishes = True`, no `clusterSelector` (a RayJob
  on an existing cluster is not queued), and the worker groups' sizes fixed
  (`replicas = minReplicas = maxReplicas`). In-tree autoscaling is admitted
  only as an elastic job: Kueue's `ElasticJobsViaWorkloadSlices` feature gate
  on and the annotation `kueue.x-k8s.io/elastic-job: "true"`. Kueue suspends
  the RayJob until it is admitted; its one Workload (pod sets `head`, each
  worker group, and `submitter`, whose pod counts against quota too) covers
  every retry.
- **A long-lived cluster:** a `RayCluster` object with the same `headGroupSpec`
  and `workerGroupSpecs` (and the queue label, to queue it). Reliant shows it as
  a run until it is deleted. RayServices are serving, not training: they are
  not shown as runs.

## The operator's metrics

```python
_telemetry = [forge.Telemetry {
    service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"
    namespaces = ["kuberay-system"], selector = {"app.kubernetes.io/name" = "kuberay-operator"}
    metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]
}]
```

`kuberay_job_execution_duration_seconds`, `kuberay_job_deployment_status`,
`kuberay_cluster_provisioned_duration_seconds`, `kuberay_cluster_condition_provisioned`
and the `*_info` series. Add it to the env's `Observability.telemetry`.

## What Reliant sees: the inventory

Declare RayJobs and RayClusters on the cluster's Kubernetes inventory
(`observability/destination/inventory-objects`), and Kueue's Workloads where
Kueue runs (exactly as `deploy/training` declares them: one entry per
resource). Each ships only its listed fields:

```python
_owners = forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
_ray_objects = [
    forge.InventoryObject {
        group = "ray.io", resource = "rayjobs"
        fields = ["spec.suspend", "spec.backoffLimit", "spec.shutdownAfterJobFinishes", "spec.submissionMode",
                  "status.jobStatus", "status.jobDeploymentStatus", "status.reason", "status.rayClusterName", "status.jobId",
                  "status.startTime", "status.endTime", "status.failed", "status.succeeded"]
        labels = ["kueue.x-k8s.io/queue-name"]
    }
    forge.InventoryObject {
        group = "ray.io", resource = "rayclusters"
        fields = ["spec.rayVersion", "spec.suspend", "status.reason",
                  "status.desiredWorkerReplicas", "status.readyWorkerReplicas", "status.availableWorkerReplicas",
                  "status.desiredCPU", "status.desiredGPU", "status.desiredMemory"]
        labels = ["kueue.x-k8s.io/queue-name", "ray.io/originated-from-crd"]
        lists = [_owners, forge.InventoryList {path = "spec.workerGroupSpecs", fields = ["groupName", "replicas", "minReplicas", "maxReplicas"], max = 4}]
    }
]
_obs = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    telemetry = _telemetry
    agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = _ray_objects}}
}
```

Reliant derives one run per RayJob (each RayCluster it created is an attempt;
queued and admitted times from its Kueue Workload) and one per RayCluster no
RayJob or RayService owns. A RayCluster's `status.state` cannot be declared
(the inventory refuses a `state` key; upstream deprecates the field): its
conditions ship with every row. Ray pods are not on the inventory, so a Ray
run has no node list or pod-start breakdown.

The Ray objects' collector config, with Kueue's Workloads, is about 160 KB;
with the whole training set of `deploy/training` on the same cluster about
400 KB, inside a ConfigMap's 1 MiB.
Declare a CRD only where its add-on runs: a cluster's `forge.NodeAgent` scopes
an inventory to it.

## Not built — do not promise

- RayService templates and serving views; Ray's own metrics (the dashboard's
  Prometheus endpoint) and the Ray dashboard in Reliant.
- `forge ml discover` writing the inventory objects or the operator's
  `forge.Telemetry`.
- Steps, losses and checkpoints of a Ray run: the training SDK
  (`reliant_forge.train`) reports a TrainJob's ranks, not a Ray Train worker's.
