---
name: deploy/training
description: Early access — run distributed training on a cluster you run with existing forge primitives only: Kueue and Kubeflow Trainer as forge.Install of forge's tested charts (or forge.Adopt), queues and a ClusterTrainingRuntime in forge.Manifests, the run as a raw TrainJob in a release-stamped forge.Manifests group with the FORGE_RUN / FORGE_RESTART_ATTEMPT / FORGE_CHECKPOINT_ROOT and OTEL pod env, optional checkpoint fencing through the training-run ledger (an ml_ledger_token ControlPlaneSecret mounted by name), and the training objects on the Kubernetes inventory. Piecemeal: each piece works alone.
---

# Training runs on a cluster you run (early access)

A training run is a **Kubeflow Trainer `TrainJob`** (which creates a JobSet, which
creates one Job per node), optionally queued by **Kueue**. forge has no typed
TrainJob or Kueue kind: the add-ons are `forge.Install` (or `forge.Adopt`) in a
`forge.MLStack` (`deploy/ml-stack`), and everything you create from them is a raw
object in `forge.Manifests`. Reliant's run view is derived from the objects'
status, shipped by the Kubernetes inventory (below).

**Piecemeal.** Nothing requires anything not named here:

- Trainer without Kueue: TrainJobs run unqueued (leave the queue-name label off).
- Kueue without Trainer: queue plain `batch/v1` Jobs or JobSets (label them with
  `kueue.x-k8s.io/queue-name`).
- The inventory objects are independent of both: declare only those whose
  add-on runs on the cluster (a CRD the API server does not serve stops the
  cluster collector at startup).

## Tested versions

forge's tested-version table (`internal/mldiscover` `TestedCharts`; this example
uses exactly it):

| Add-on | `forge.HelmChart` | Values that matter |
| --- | --- | --- |
| Kueue | `oci://registry.k8s.io/kueue/charts/kueue` `0.21.0`, namespace `kueue-system` | `managerConfig.mode = "structured"`, `structuredOverrides.integrations.frameworks` incl. `trainer.kubeflow.org/trainjob`, `ray.io/rayjob` and `ray.io/raycluster` (`deploy/ray`; each switches on only once its CRD is served), `pod` and `deployment` (spares need the last two); `waitForPodsReady`, with no `enable` key: the block turns it on, and Kueue 0.21 refuses `enable` and crash-loops (all-or-nothing start; a gang that is not Ready in `timeout` is evicted `PodsReadyTimeout` and requeued) |
| Kubeflow Trainer | `oci://ghcr.io/kubeflow/charts/kubeflow-trainer` `2.4.0`, namespace `kubeflow-system` | none. It brings **JobSet 0.13.0** as a subchart; where JobSet already runs, adopt it and set `values = {jobset = {install = False}}`. Its built-in runtimes are off by default (their installer is a Helm hook Job): declare a `ClusterTrainingRuntime` yourself |

Both are operators with CRDs: `delivery = "bootstrap"` (the default), applied with
`forge env deploy <env> --target kubeflow-trainer`, then `--target kueue` (Trainer
first, so Kueue finds the TrainJob CRD when it starts). Already running? Use
`forge.Adopt {kind = "kueue"}` / `forge.Adopt {kind = "kubeflow-trainer"}`
instead; render refuses an Install of a kind in `observed`.

`forge ml discover` (`ml/discover`) writes this for you: on a cluster whose GPU
Jobs run with no queue, finding `gpu-jobs-bypass-queue` proposes both Installs
exactly as above (Trainer only where none runs; `jobset = {install = False}`
where JobSet does), commented out in the proposed ml.k, and adopts what runs.
Its `ml_inventory_objects` holds the inventory objects below for the add-ons it
adopts or installs: Kueue's three where Kueue runs, JobSet's with its Jobs and
pods where JobSet runs or Trainer brings it, TrainJobs where Trainer runs.

## The template

```python
import forge

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}
_release = str(option("release_version")) if option("release_version") else "dev"

# In the env's forge.Bundle: ml_stacks = _ml_stacks, manifests = _manifests,
# observability = _obs (the inventory section below).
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
        kind = "kubeflow-trainer"
        chart = forge.HelmChart {name = "kubeflow-trainer", oci = "oci://ghcr.io/kubeflow/charts/kubeflow-trainer", version = "2.4.0", namespace = "kubeflow-system"}
    }]
}]

_manifests = [
    forge.Manifests {
        name = "training-queues", cluster = "k3d-gpu", namespace = "ml"
        objects = [
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ResourceFlavor", metadata = {name = "gpu"}}
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ClusterQueue", metadata = {name = "training"}, spec = {
                namespaceSelector = {}
                resourceGroups = [{coveredResources = ["cpu", "memory", "nvidia.com/gpu"], flavors = [{name = "gpu", resources = [
                    {name = "cpu", nominalQuota = "16"}, {name = "memory", nominalQuota = "64Gi"}, {name = "nvidia.com/gpu", nominalQuota = "4"}]}]}]
            }}
            {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "LocalQueue", metadata = {name = "team-a"}, spec = {clusterQueue = "training"}}
            {apiVersion = "v1", kind = "PersistentVolumeClaim", metadata = {name = "training-checkpoints"}, spec = {
                accessModes = ["ReadWriteMany"], storageClassName = "nfs-rwx"
                resources = {requests = {storage = "100Gi"}}
            }}
            # torchrun; the backend (nccl, or gloo on CPU) is the training script's choice.
            {apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "ClusterTrainingRuntime", metadata = {name = "torch-distributed", labels = {"trainer.kubeflow.org/framework" = "torch"}}, spec = {
                mlPolicy = {numNodes = 1, torch = {}}
                template = {spec = {replicatedJobs = [{name = "node", template = {metadata = {labels = {"trainer.kubeflow.org/trainjob-ancestor-step" = "trainer"}}, spec = {template = {spec = {
                    volumes = [{name = "checkpoints", persistentVolumeClaim = {claimName = "training-checkpoints"}}]
                    containers = [{name = "node", image = "pytorch/pytorch:2.15.0-cuda13.4-cudnn9-runtime", volumeMounts = [{name = "checkpoints", mountPath = "/ckpt"}]}]}}}}}]}}
            }}
        ]
    }
    forge.Manifests {
        name = "train-llama", cluster = "k3d-gpu", namespace = "ml"
        stamp_release = True          # app.kubernetes.io/version + forge.dev/release on the TrainJob
        objects = [{
            apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "TrainJob"
            metadata = {name = "llama-ft", labels = {"kueue.x-k8s.io/queue-name" = "team-a"}}   # omit: unqueued
            spec = {
                runtimeRef = {name = "torch-distributed", kind = "ClusterTrainingRuntime"}
                trainer = {
                    image = "registry.example.com/acme/train:1", command = ["torchrun", "train.py"], numNodes = 2
                    resourcesPerNode = {requests = {cpu = "2", memory = "8Gi", "nvidia.com/gpu" = "1"}, limits = {"nvidia.com/gpu" = "1"}}
                    env = [
                        # Run = the JobSet (its uid); attempt = JobSet restart + 1.
                        {name = "FORGE_RUN", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/jobset-uid']"}}}
                        {name = "FORGE_RESTART_ATTEMPT", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/restart-attempt']"}}}
                        {name = "FORGE_CHECKPOINT_ROOT", value = "/ckpt/$(FORGE_RUN)"}   # same run directory across attempts
                        {name = "OTEL_SERVICE_NAME", value = "llama-ft"}
                        {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}
                        {name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = forge.otlp_value("endpoint", _obs, "k3d-gpu")}
                        {name = "OTEL_EXPORTER_OTLP_PROTOCOL", value = "http/protobuf"}
                    ]
                }
            }
        }]
    }
]
```

- **Storage prerequisite:** replace `nfs-rwx` with your cluster's installed RWX
  StorageClass (for example, an NFS CSI provisioner backed by durable storage).
  The shared filesystem must support POSIX advisory locks, exclusive creates,
  rename and fsync across nodes; local-path / RWO storage is not sufficient.
  The PVC lives in `ml`; every TrainJob using this runtime must run in a
  namespace with that claim. The runtime mounts it into every `node` container,
  including replacement pods. Kubernetes expands `$(FORGE_RUN)` from the earlier
  env entry, isolating each JobSet UID while preserving its directory across
  restart attempts. Retain the PVC and its backing storage for recovery; do not
  delete them with a completed run. A new JobSet UID starts a new directory.
- forge injects no env into a raw object: the `OTEL_*` env above is yours, and
  `forge.otlp_value` resolves the cluster's collector (`observability/third-party`).
  `stamp_release` stamps the TrainJob itself, not its pods: put the release in
  `OTEL_RESOURCE_ATTRIBUTES` as above.
- The SDK (`reliant_forge.train`) reads `FORGE_RUN`, `FORGE_RESTART_ATTEMPT`
  and `FORGE_CHECKPOINT_ROOT`; `FORGE_ATTEMPT`, `FORGE_CHECKPOINT_DIR` and
  `FORGE_RESUME_FROM` override what it derives.
- A Lightning or Hugging Face Trainer script needs one line:
  `callbacks=[ReliantCallback()]` from `reliant_forge.train.lightning`
  (extra `reliant-forge[lightning]`) or `reliant_forge.train.hf` (`[hf]`). It
  starts the run, times each optimizer step, logs loss and learning rate, and
  records the framework's own checkpoint saves and loads as
  `ml.checkpoint.*` spans (recorded, not fenced: for fenced saves call
  `run.checkpoints.save` from every rank). The Lightning callback also records
  the exception that ends a fit. Detail: forge's `sdk/python/README.md`.
- Fenced checkpoints through the control plane's training-run ledger: below.
- `ClusterQueue`, `ResourceFlavor`, `Cohort`, `WorkloadPriorityClass`,
  `AdmissionCheck`, `Topology` and `ClusterTrainingRuntime` are cluster-scoped:
  forge writes no namespace onto them.
- On a CPU-only test cluster, fake-gpu-operator advertises `nvidia.com/gpu`;
  train with gloo.

## The ledger fence (optional)

`run.checkpoints.save` fences a stale attempt with a file (`EPOCH`), which is
best-effort across hosts. With a **training-run ledger** the control plane
decides every publish instead: rank 0 begins the attempt and gets an epoch, a
stale incarnation's publish is refused atomically, and resume is bound to the
run's own checkpoint root (the manifest and every shard's sha256 checked;
forge's `sdk/python/README.md`, "The ledger fence"). The SDK turns it on when it
finds `FORGE_ML_LEDGER_URL` and `FORGE_ML_LEDGER_TOKEN_FILE`; an unreachable
ledger never stops training (it falls back to the file fence and reconciles
later), and `FORGE_ML_LEDGER=required` makes it strict.

The credential is an access token with scope `ml:ledger`, bound to the env,
which the control plane delivers and renews as a `forge.ControlPlaneSecret` of
kind `ml_ledger_token` (keys `token` and `url`; `deploy/control-plane-secret`).
forge mounts it into **no** workload: the training pods mount it by name. Three
additions to the template above:

```python
# 1. The Secret, in the Bundle. Needs control_plane = forge.ControlPlane {} and
#    a connected cluster (_gpu with connected_cluster = "..."); one per namespace
#    that runs TrainJobs.
control_plane_secrets = [forge.ControlPlaneSecret {
    name = "reliant-ml-ledger", cluster = _gpu, kind = "ml_ledger_token"
}]

# 2. In the ClusterTrainingRuntime's pod spec: an OPTIONAL directory volume, so
#    pods start before the first delivery and pick up a renewal in place.
volumes = [
    {name = "checkpoints", persistentVolumeClaim = {claimName = "training-checkpoints"}}
    {name = forge.ML_LEDGER_VOLUME, secret = {secretName = "reliant-ml-ledger", optional = True,
        items = [{key = "token", path = forge.ML_LEDGER_TOKEN_FILE}]}}
]
containers = [{name = "node", image = "...", volumeMounts = [
    {name = "checkpoints", mountPath = "/ckpt"}
    {name = forge.ML_LEDGER_VOLUME, mountPath = forge.ML_LEDGER_DIR, readOnly = True}
]}]

# 3. In the TrainJob's trainer.env, beside FORGE_RUN and FORGE_CHECKPOINT_ROOT:
#    Use your control plane's base URL (this is not a secret).
{name = "FORGE_ML_LEDGER_URL", value = "https://admin.reliantapi.com"}
{name = "FORGE_ML_LEDGER_TOKEN_FILE", value = forge.ML_LEDGER_DIR + "/" + forge.ML_LEDGER_TOKEN_FILE}
{name = "POD_NAMESPACE", valueFrom = {fieldRef = {fieldPath = "metadata.namespace"}}}   # the run's project
```

- **Supply the URL before the pod starts, independently of the Secret.** The
  SDK reads these env settings once. An optional `secretKeyRef` for the URL
  would leave it absent forever if the first delivery arrives after startup.
  With the URL and token-file path already set, auto mode uses the file fence
  until the token appears, then retries the ledger on the next save without
  restarting. Only the token is projected from the Secret; use a directory
  mount, never `subPath`. Required mode fails closed while the token is absent.
- **The checkpoint root must hold every attempt's files.** Resume uses a
  checkpoint only inside the run's `FORGE_CHECKPOINT_ROOT` (`/ckpt/$(FORGE_RUN)`
  above), and the ledger refuses a publish outside the root an attempt declared.
  `FORGE_CHECKPOINT_DIR`, if you set it, must lie inside the root.
- The `ClusterTrainingRuntime` is cluster-scoped, but its volume names the
  Secret in the TrainJob's namespace: declare the Secret in each namespace that
  runs TrainJobs on that runtime.
- **No connected cluster?** Mint the token yourself and keep it in a Secret of
  your own with the same name and keys (`token`, `url`):
  `reliant forge cloud token create --env <env> --name train-ledger --scopes ml:ledger --bind-env <environment-id>`.
  `ml:ledger` cannot be minted unbound.
- **The control plane must serve the ledger** (`MlTrainingLedgerService`). One
  that does not answers Unimplemented, and the SDK uses the file fence with one
  warning, exactly as without the Secret.

## What Reliant sees: the inventory

Declare the run's objects on the cluster's Kubernetes inventory
(`observability/destination/inventory-objects`); each `forge.InventoryObject`
ships only its listed fields. The training set, all `watch`:

```python
_owners = forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
_job_status = ["name", "ready", "succeeded", "failed", "active", "suspended"]
_jobset_labels = ["jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt", "jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index"]
_obs = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = [
        forge.InventoryObject {                                   # with Kueue only
            group = "kueue.x-k8s.io", resource = "workloads"
            fields = ["spec.queueName", "spec.priority", "spec.priorityClassName", "spec.active", "status.admission.clusterQueue", "status.requeueState.count"]
            labels = ["kueue.x-k8s.io/queue-name"]
            lists = [
                _owners
                forge.InventoryList {path = "spec.podSets", fields = ["name", "count"]}
                forge.InventoryList {path = "status.admission.podSetAssignments", fields = ["name", "count", "flavors", "resourceUsage"]}
                forge.InventoryList {path = "status.schedulingStats.evictions", fields = ["reason", "underlyingCause", "count"]}
                forge.InventoryList {path = "status.resourceRequests", fields = ["name", "resources"]}   # a quantity map ships whole
            ]
        }
        forge.InventoryObject {                                   # with Kueue only: quota and usage
            group = "kueue.x-k8s.io", resource = "clusterqueues"
            fields = ["spec.cohort", "spec.cohortName", "spec.queueingStrategy", "spec.stopPolicy", "spec.preemption.withinClusterQueue",
                      "spec.preemption.reclaimWithinCohort", "status.pendingWorkloads", "status.admittedWorkloads"]
            lists = [
                forge.InventoryList {path = "spec.resourceGroups", max = 2, lists = [
                    forge.InventoryList {path = "flavors", fields = ["name"], max = 4, lists = [
                        forge.InventoryList {path = "resources", fields = ["name", "nominalQuota", "borrowingLimit", "lendingLimit"], max = 4}]}]}
                forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], max = 8, lists = [
                    forge.InventoryList {path = "resources", fields = ["name", "total", "borrowed"], max = 4}]}
            ]
        }
        forge.InventoryObject {group = "kueue.x-k8s.io", resource = "localqueues", fields = ["spec.clusterQueue"]}   # with Kueue only
        forge.InventoryObject {                                   # with JobSet (Trainer brings it)
            group = "jobset.x-k8s.io", resource = "jobsets"
            fields = ["spec.failurePolicy.maxRestarts", "spec.suspend", "status.restarts", "status.restartsCountTowardsMax", "status.terminalState"]
            lists = [_owners, forge.InventoryList {path = "status.replicatedJobsStatus", fields = _job_status}]
        }
        forge.InventoryObject {                                   # with Trainer only
            group = "trainer.kubeflow.org", resource = "trainjobs"
            fields = ["spec.runtimeRef.name", "spec.runtimeRef.kind", "spec.trainer.numNodes", "spec.trainer.numProcPerNode", "spec.trainer.image", "spec.suspend"]
            lists = [forge.InventoryList {path = "status.jobsStatus", fields = _job_status}]
        }
        forge.InventoryObject {
            group = "batch", resource = "jobs", label_selector = "jobset.sigs.k8s.io/jobset-name"
            fields = ["status.startTime", "status.completionTime", "status.active", "status.failed", "status.succeeded", "status.ready"]
            labels = _jobset_labels
            lists = [_owners]
        }
        forge.InventoryObject {
            resource = "pods", label_selector = "jobset.sigs.k8s.io/jobset-name"
            fields = ["spec.nodeName", "status.phase", "status.reason", "status.startTime"]
            labels = _jobset_labels + ["batch.kubernetes.io/job-completion-index"]
            lists = [
                forge.InventoryList {path = "spec.containers", fields = ["name", "image", "resources.requests", "resources.limits"]}
                forge.InventoryList {path = "status.containerStatuses", fields = ["name", "restartCount", "ready", "imageID", "state.running.startedAt", "state.terminated.reason", "state.terminated.exitCode", "state.terminated.startedAt", "state.terminated.finishedAt", "lastState.terminated.reason", "lastState.terminated.exitCode", "lastState.terminated.finishedAt"]}
            ]
        }
    ]}}
}
```

Conditions (with `lastTransitionTime`) and events.k8s.io Events ship for every
row already. Quota is lists inside lists: each nested `max` multiplies with the
ones around it (2 groups x 4 flavors x 4 resources), at most 64 in all; raise a
max only for a ClusterQueue that has more. Several stacks on several clusters: put the inventory on each
cluster's `forge.NodeAgent` so a CRD is declared only where it is served.

## Not built — do not promise

- A render error for a queue-name label on a cluster whose MLStack neither
  installs nor adopts Kueue (ml-mvp §3.2): not built, because raw Kueue
  installs outside an MLStack are valid today. Kueue leaves such a TrainJob
  unmanaged, so it runs unqueued.
- Automatic remediation: a later phase. The ledger's control-plane side
  (`MlTrainingLedgerService`, the run tables, supersession from the inventory)
  ships separately; until a control plane serves it, the SDK keeps the file
  fence.

## Rewind after a loss spike (ML remediation, optional)

A `forge.Remediation` rule `{on = "loss_spike", do = ["rewind"], skip_data = True}`
rewinds a run past a loss spike to its newest checkpoint the ledger published
before the spike. The executor records and fences the rewind on the ledger
first (the old attempt's publishes are refused from then on), then writes the
ConfigMap `forge-rewind-<JobSet name>` (for a TrainJob, its name) and deletes
the run's pods so JobSet restarts it. A rewind waits for a person's approval
unless the rule says `approve = False`: it changes the order of the training
data. For the restarted workers to read it, load that ConfigMap in the pod
spec, optional so the run starts without one:

```python
containers = [{name = "node", image = "...", envFrom = [
    {configMapRef = {name = "forge-rewind-" + "<the TrainJob's name>", optional = True}}
]}]
```

It carries `FORGE_RESUME_FROM` (the fenced checkpoint's manifest),
`FORGE_RESUME_ATTEMPT` (the attempt they apply to; a later restart resumes
from its newest checkpoint as usual, never from one the rewind discarded: an
earlier attempt's past the rewind's step, whose record the SDK moves to
`orphaned/`) and, with `skip_data`, `FORGE_SKIP_DATA`
(`<from>:<to>`): `run.skip_data` returns `(from, to)`, and the training loop
advances its data iterator past what steps from+1 through `to` consumed.
