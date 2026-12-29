---
name: deploy/ray/serving
description: Early access — serve with Ray on a cluster you run, with existing forge primitives only: a raw RayService (a Ray Serve app behind a stable Service) in a release-stamped forge.Manifests group, how to call it, its upgrades (active and pending clusters, upgradeStrategy), where Kueue stands on RayServices, Ray Serve's metrics through a forge.Telemetry on the Ray head, and RayServices on the Kubernetes inventory.
---

# Serving with Ray (early access)

A **RayService** runs a Ray Serve app on a RayCluster it owns and keeps a
stable Service in front of it; when the cluster's spec changes it brings up a
new cluster, moves the traffic and deletes the old one. forge has no typed
kind: KubeRay is installed or adopted as in `deploy/ray` (no Kueue needed),
and the RayService is a raw object in `forge.Manifests`.

## The template

A CPU RayService serving a small computed answer: `GET /?n=6` returns
`{"n": 6, "answer": 42}`. The app is Python in a ConfigMap, on the Ray
container's `PYTHONPATH`; yours ships in your own image (`FROM
rayproject/ray:2.52.0-py311-cpu`).

```python
import forge
import yaml

_release = str(option("release_version")) if option("release_version") else "dev"
_ray_image = "rayproject/ray:2.52.0-py311-cpu"      # -gpu images for GPU replicas

_app_py = """from ray import serve
from starlette.requests import Request


@serve.deployment(ray_actor_options={"num_cpus": 0.25})
class Answer:
    async def __call__(self, request: Request) -> dict:
        n = int(request.query_params.get("n", "6"))
        return {"n": n, "answer": n * 7}


app = Answer.bind()
"""

# In the env's forge.Bundle: manifests = _manifests.
_manifests = [forge.Manifests {
    name = "answer", cluster = "k3d-gpu", namespace = "ml"
    stamp_release = True          # app.kubernetes.io/version + forge.dev/release on each object
    objects = [
        {apiVersion = "v1", kind = "ConfigMap", metadata = {name = "answer-app"}, data = {"answer.py" = _app_py}}
        {
            apiVersion = "ray.io/v1", kind = "RayService"
            metadata = {name = "answer"}
            spec = {
                upgradeStrategy = {type = "NewCluster"}   # the default; "None" under Kueue (below)
                serveConfigV2 = yaml.encode({applications = [{name = "answer", import_path = "answer:app", route_prefix = "/"}]})
                rayClusterConfig = {
                    rayVersion = "2.52.0"                 # the image's Ray
                    headGroupSpec = {rayStartParams = {}, template = {
                        metadata = {labels = {"app.kubernetes.io/instance" = "answer"}}   # the metrics' selector
                        spec = {
                            containers = [{
                                name = "ray-head", image = _ray_image
                                resources = {requests = {cpu = "1", memory = "2Gi"}, limits = {cpu = "1", memory = "2Gi"}}
                                env = [
                                    {name = "PYTHONPATH", value = "/home/ray/serve"}
                                    {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}
                                ]
                                volumeMounts = [{name = "app", mountPath = "/home/ray/serve"}]
                            }]
                            volumes = [{name = "app", configMap = {name = "answer-app"}}]
                        }
                    }}
                }
            }
        }
    ]
    # Ray Serve's metrics, from the head's metrics port (below).
    telemetry = [forge.Telemetry {
        selector = {"ray.io/node-type" = "head", "app.kubernetes.io/instance" = "answer"}
        metrics = [forge.MetricsScrape {port = 8080, allow = "ray_serve_.*"}]
    }]
}]
```

- **Head only, on purpose:** the head's CPU runs the replica, so every Serve
  process (controller, proxy, replicas) reports from the one pod the
  telemetry scrapes. More capacity: `workerGroupSpecs` as in `deploy/ray`,
  and a second telemetry entry selecting `ray.io/node-type = worker` (same
  port), or the replicas and proxies on workers go unscraped.
- **GPU replicas:** a `-gpu` image, `nvidia.com/gpu` in a worker group's
  requests and limits, and `ray_actor_options={"num_gpus": 1}`.

## Calling it

KubeRay creates `<name>-serve-svc` (port 8000, the Serve proxy) and
`<name>-head-svc` (dashboard 8265, metrics 8080). The serve Service keeps its
name across upgrades: KubeRay points it at whichever cluster is active.

```bash
curl "http://answer-serve-svc.ml.svc:8000/?n=6"        # in the cluster
kubectl -n ml port-forward svc/answer-serve-svc 8000   # from your machine
```

Expose it beyond the cluster with your own Ingress or Gateway to that
Service. The RayService is Ready (condition `Ready`) once a cluster serves
every application; `status.numServeEndpoints` counts the pods behind it.

## Upgrades: active and pending clusters

`status.activeServiceStatus` is the cluster serving now;
`status.pendingServiceStatus` is the one being brought up. What a change does:

| Change | Effect |
| --- | --- |
| `serveConfigV2` only | applied to the active cluster in place; no new cluster |
| worker `replicas` only, or a worker group added | the active cluster is updated in place |
| anything else in `rayClusterConfig` (image, env, resources, head) | `upgradeStrategy` decides |

`upgradeStrategy.type`:

- **`NewCluster`** (the default): a pending cluster is created; when it
  serves every application the serve Service switches to it, it becomes
  active, and the old one is deleted after `rayClusterDeletionDelaySeconds`
  (60). Needs room for both clusters for a while (condition
  `UpgradeInProgress` meanwhile).
- **`NewClusterWithIncrementalUpgrade`**: traffic moves in steps through the
  Gateway API (`clusterUpgradeOptions`: a Gateway class, step size, interval).
  Needs a Gateway API implementation in the cluster.
- **`None`**: no new cluster; a cluster change is not rolled out, so you
  delete and recreate the RayService (downtime). The only choice for a queued
  RayService.

The template's `OTEL_RESOURCE_ATTRIBUTES` carries the release, so every
release changes the cluster's spec and rolls a new cluster; a release that
changes only `serveConfigV2` would not, without it.

## Kueue and RayServices

Kueue 0.21 has a RayService integration (`ray.io/rayservice`); its chart's
defaults enable it, but forge's tested Kueue values (`deploy/ray`) leave it
out, so there Kueue ignores RayServices. Enabled (add `"ray.io/rayservice"`
to the frameworks), Kueue manages a RayService that carries the
`kueue.x-k8s.io/queue-name` label (an unlabelled one stays unmanaged unless
`manageJobsWithoutQueueName`):

- one Workload per RayService (pod sets `head` and each worker group),
  holding its quota for as long as the service lives: a service never
  finishes. Kueue keeps it suspended (`spec.suspend`) until admitted;
- its webhook refuses a queued RayService unless `upgradeStrategy.type =
  "None"` (a zero-downtime upgrade needs a second cluster's quota; Kueue's
  `ElasticJobsViaWorkloadSlices` gate with the annotation
  `kueue.x-k8s.io/elastic-job: "true"` is the exception), and applies a
  queued RayJob's worker rules: fixed worker groups, no in-tree autoscaling.

Serving usually runs outside the batch queues; queue it when it shares a
quota with them.

## Metrics: Ray Serve on the head

KubeRay starts every Ray node with its metrics on port 8080 (container port
`metrics`); a node reports the Serve processes it runs. The template's
telemetry scrapes the head and keeps `ray_serve_*`. What Ray 2.52 exports
there, as seen on a live head (each also labelled `Component`, `NodeAddress`,
`SessionName`, `Version`, `WorkerId`):

| Metric | Labels |
| --- | --- |
| `ray_serve_num_http_requests_total` | `application`, `route`, `method`, `status_code` |
| `ray_serve_http_request_latency_ms` (histogram) | `application`, `route`, `method`, `status_code` |
| `ray_serve_num_http_error_requests_total` | `application`, `route`, `method`, `error_code` |
| `ray_serve_num_ongoing_http_requests` | `node_id`, `node_ip_address` |
| `ray_serve_deployment_replica_healthy` | `application`, `deployment`, `replica` |
| `ray_serve_deployment_processing_latency_ms` (histogram), `ray_serve_deployment_request_counter_total`, `ray_serve_deployment_error_counter_total` | `application`, `deployment`, `replica`, `route` |

No metric names the RayCluster: a scraped row carries the pod as the `pod`
attribute (the head is `<rayCluster>-head-<suffix>`, so it names the cluster
that served) and the namespace as `k8s.namespace.name`. `deploy/ray`'s Ray
scrape (every Ray node, `allow = "ray_.*"`) already covers this head: where
you declare it, leave this one out, or the head is scraped twice.

## What Reliant sees: the inventory

Add RayServices to the cluster's Kubernetes inventory beside `deploy/ray`'s
Ray objects (`_ray_objects` there):

```python
_rayservices = forge.InventoryObject {
    group = "ray.io", resource = "rayservices"
    fields = ["spec.upgradeStrategy.type", "status.serviceStatus", "status.numServeEndpoints",
              "status.activeServiceStatus.rayClusterName", "status.activeServiceStatus.applicationStatuses",
              "status.pendingServiceStatus.rayClusterName", "status.pendingServiceStatus.applicationStatuses"]
    labels = ["app.kubernetes.io/version", "forge.dev/workload"]
}
# agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = _ray_objects + [_rayservices]}}
```

`applicationStatuses` ships flattened (`…applicationStatuses.answer.status`,
`…answer.serveDeploymentStatuses.Answer.status`), every `message` dropped;
conditions (`Ready`, `UpgradeInProgress`) ship on every row. The release is
the `app.kubernetes.io/version` label (`forge.dev/release` is an annotation
on stamped objects, and annotations never ship). Reliant reads a RayService
as an inference service whose revisions are its active and pending
RayClusters; those clusters are not training runs. With RayServices, the Ray
objects' collector config grows to about 170 KB.

## Not built — do not promise

- Autoscaling replicas from Reliant, or Serve's own autoscaler shown in it.
- The Ray dashboard in Reliant.
