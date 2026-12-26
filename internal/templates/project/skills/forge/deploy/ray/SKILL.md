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

**Serving:** a RayService (Ray Serve behind a stable Service, zero-downtime upgrades, Serve metrics) is `deploy/ray/serving`.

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
the Install above, commented out, with a reason naming the finding. Either way
its proposal also writes the operator's `forge.Telemetry` below (an adopted
operator's own selector) in `ml_telemetry`, and the RayJob and RayCluster
objects below in `ml_inventory_objects` (Kueue's beside them where Kueue runs),
each commented out with a suggested Install.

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
        env = [
            {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}
            # The Ray cluster (KubeRay labels every head and worker pod) and its
            # namespace: reliant_forge.train.ray's run id, ray:<namespace>/<cluster>.
            {name = "FORGE_RAY_CLUSTER", valueFrom = {fieldRef = {fieldPath = "metadata.labels['ray.io/cluster']"}}}
            {name = "K8S_NAMESPACE", valueFrom = {fieldRef = {fieldPath = "metadata.namespace"}}}
            {name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = forge.otlp_value("endpoint", _obs, "k3d-gpu")}
            {name = "OTEL_EXPORTER_OTLP_PROTOCOL", value = "http/protobuf"}
        ]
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

## Metrics

Two `forge.Telemetry` in the env's `Observability.telemetry`: the KubeRay
operator's, and Ray's own from every Ray node.

```python
_telemetry = [
    forge.Telemetry {
        service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["kuberay-system"], selector = {"app.kubernetes.io/name" = "kuberay-operator"}
        metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]
    }
    forge.Telemetry {
        service_name = "ray", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["ml"], selector = {"ray.io/is-ray-node" = "yes"}   # head and workers
        metrics = [forge.MetricsScrape {port = 8080, allow = "ray_.*", sample_limit = 20000}]
    }
]
```

- **The operator** (`kuberay`): `kuberay_job_execution_duration_seconds`
  (labels `job_deployment_status`, `retry_count`), `kuberay_job_deployment_status`,
  `kuberay_cluster_provisioned_duration_seconds`,
  `kuberay_cluster_condition_provisioned` and the `*_info` series, each with
  the object's `name`, `namespace` and `uid`. Job series appear once a RayJob
  exists.
- **Ray's nodes** (`ray`): KubeRay gives every Ray container port 8080
  (named `metrics`), Ray's metrics export port. Each node exports only its
  own figures (`ray_node_cpu_utilization`, `ray_node_mem_used`,
  `ray_object_store_used_memory`, the `ray_tasks` it owns or runs), so the
  selector takes every node; `{"ray.io/node-type" = "head"}` alone gets the
  head's node, the cluster's actors and its Serve proxy, not the workers'.
  Ray Serve adds `ray_serve_num_http_requests_total`,
  `ray_serve_http_request_latency_ms` and
  `ray_serve_deployment_replica_healthy`. A busy cluster exports thousands
  of series per node (`ray_tasks` per worker, state and task name): a scrape
  over `sample_limit` fails whole (`up` = 0), hence 20000.
- **Which cluster:** Ray's series name no RayCluster, but the scrape stamps
  the pod (`pod`; KubeRay names a head `<cluster>-head-<suffix>`) and every
  series of a cluster carries its `SessionName`, which ties a worker to its
  head. The cluster collector's `k8s.cluster.name` tells apart two
  RayClusters of the same namespace and name in different Kubernetes
  clusters: the dashboard draws them as separate series.
- **What reads it:** a project that declares either gets the built-in **Ray
  dashboard** (`ray`: clusters, nodes and their CPU, GPU and memory, tasks
  and actors by state, the object store, RayJobs and RayClusters, Serve
  requests and latency), and a Ray run in Reliant's Training view shows its
  cluster's CPU and object store use.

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

## Steps, loss and checkpoints

Install `reliant-forge[ray,otlp]` in the Ray image (head and workers) and call
it inside the `train_loop_per_worker`. It reports the same run, attempt, step
and checkpoint telemetry as a TrainJob (`deploy/training`), so Reliant fills a
Ray run's steps, loss, checkpoints and rank pace:

```python
import ray.train
from reliant_forge.train import ray as forge_ray

def train_loop_per_worker(config):
    run = forge_ray.init(total_steps=config["steps"])   # rank = ray.train.get_context().get_world_rank()
    for step in run.steps(0, config["steps"]):
        loss = train_step()
        run.log(step, loss=loss)                        # ml.train.step log record, from rank 0
        if step % 100 == 0:                             # an ml.checkpoint.save span with step and URI
            forge_ray.report({"loss": loss}, checkpoint=ray.train.Checkpoint.from_directory(ckpt_dir))
    run.close()
```

The template's env names the run: `ml.run.id` is `ray:<K8S_NAMESPACE>/<FORGE_RAY_CLUSTER>`
(`FORGE_RUN` wins when you set it), with `ray.cluster.name` and
`k8s.namespace.name` on the resource; Reliant joins the rows to the RayCluster
they came from, whose attempt they are. `forge_ray.report` wraps
`ray.train.report`; Ray writes its own checkpoints, so they are recorded, not
fenced. **The training-run ledger fence is not supported for Ray** (the SDK's
file fence only). A runnable CPU example: forge's
`sdk/python/examples/ray_train_example.py` and `Dockerfile.ray`; detail in
forge's `sdk/python/README.md`, "Ray Train".

## Not built — do not promise

- The training-run ledger's checkpoint fence for Ray Train (the SDK records a
  Ray checkpoint, it does not fence it).
- GPU Ray metrics (`ray_node_gpus_utilization`, `ray_node_gram_used`): read by
  the Ray dashboard, never seen on a live GPU node.
