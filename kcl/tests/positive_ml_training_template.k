"""
Positive test — the deploy/training skill's template, with existing
primitives only: Kueue and Kubeflow Trainer as forge.Install of their
tested charts (internal/mldiscover TestedCharts) in an MLStack; queues and a
ClusterTrainingRuntime as forge.Manifests; the run as a raw TrainJob in a
release-stamped forge.Manifests group; the training objects declared on the
Kubernetes inventory.

WHAT THIS PINS
  * both Installs lower to bootstrap helm_charts on the stack's cluster with
    their pinned OCI ref, version and values (Kueue's TrainJob integration
    and waitForPodsReady);
  * the TrainJob is stamped with the release (label + annotation) and owner,
    placed on the cluster and the group's namespace; its pod env (FORGE_RUN,
    FORGE_RESTART_ATTEMPT from the JobSet labels, FORGE_CHECKPOINT_ROOT,
    OTEL_*) is kept as written;
  * Kueue's cluster-scoped ClusterQueue / ResourceFlavor and Trainer's
    ClusterTrainingRuntime get no namespace; the LocalQueue does;
  * the training objects (with Kueue's ClusterQueue quota, nested lists)
    reach the agent record's inventory.
"""
# kcl-args: release_version="v2.0.0"

import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}
_obs = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = _training_objects}}
}

_owners = forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
_job_status = ["name", "ready", "succeeded", "failed", "active", "suspended"]
_jobset_labels = ["jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt", "jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index"]
_training_objects = [
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "workloads"
        fields = ["spec.queueName", "spec.priority", "spec.priorityClassName", "spec.active", "status.admission.clusterQueue", "status.requeueState.count"]
        labels = ["kueue.x-k8s.io/queue-name"]
        lists = [
            _owners
            forge.InventoryList {path = "spec.podSets", fields = ["name", "count"]}
            forge.InventoryList {path = "status.admission.podSetAssignments", fields = ["name", "count", "flavors", "resourceUsage"]}
            forge.InventoryList {path = "status.schedulingStats.evictions", fields = ["reason", "underlyingCause", "count"]}
            # A quantity map ships whole, as a Node's capacity does.
            forge.InventoryList {path = "status.resourceRequests", fields = ["name", "resources"]}
        ]
    }
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "clusterqueues"
        fields = ["spec.cohort", "spec.cohortName", "spec.queueingStrategy", "spec.stopPolicy", "spec.preemption.withinClusterQueue", "spec.preemption.reclaimWithinCohort", "status.pendingWorkloads", "status.admittedWorkloads"]
        lists = [
            # Quota, three lists deep: 2 groups x 4 flavors x 4 resources.
            forge.InventoryList {path = "spec.resourceGroups", max = 2, lists = [
                forge.InventoryList {path = "flavors", fields = ["name"], max = 4, lists = [
                    forge.InventoryList {path = "resources", fields = ["name", "nominalQuota", "borrowingLimit", "lendingLimit"], max = 4}
                ]}
            ]}
            forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], max = 8, lists = [
                forge.InventoryList {path = "resources", fields = ["name", "total", "borrowed"], max = 4}
            ]}
        ]
    }
    forge.InventoryObject {group = "kueue.x-k8s.io", resource = "localqueues", fields = ["spec.clusterQueue"]}
    forge.InventoryObject {
        group = "jobset.x-k8s.io", resource = "jobsets"
        fields = ["spec.failurePolicy.maxRestarts", "spec.suspend", "status.restarts", "status.restartsCountTowardsMax", "status.terminalState"]
        lists = [_owners, forge.InventoryList {path = "status.replicatedJobsStatus", fields = _job_status}]
    }
    forge.InventoryObject {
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
]

_release = str(option("release_version")) if option("release_version") else "dev"

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    observability = _obs
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
    ml_stacks = [forge.MLStack {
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
    manifests = [
        forge.Manifests {
            name = "training-queues"
            cluster = "k3d-gpu"
            namespace = "ml"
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
                {apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "ClusterTrainingRuntime", metadata = {name = "torch-distributed", labels = {"trainer.kubeflow.org/framework" = "torch"}}, spec = {
                    mlPolicy = {numNodes = 1, torch = {}}
                    template = {spec = {replicatedJobs = [{name = "node", template = {metadata = {labels = {"trainer.kubeflow.org/trainjob-ancestor-step" = "trainer"}}, spec = {template = {spec = {
                        volumes = [{name = "checkpoints", persistentVolumeClaim = {claimName = "training-checkpoints"}}]
                        containers = [{name = "node", image = "pytorch/pytorch:2.15.0-cuda13.4-cudnn9-runtime", volumeMounts = [{name = "checkpoints", mountPath = "/ckpt"}]}]}}}}}]}}
                }}
            ]
        }
        forge.Manifests {
            name = "train-llama"
            cluster = "k3d-gpu"
            namespace = "ml"
            stamp_release = True
            objects = [{
                apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "TrainJob"
                metadata = {name = "llama-ft", labels = {"kueue.x-k8s.io/queue-name" = "team-a"}}
                spec = {
                    runtimeRef = {name = "torch-distributed", kind = "ClusterTrainingRuntime"}
                    trainer = {
                        image = "registry.example.com/acme/train:1", command = ["torchrun", "train.py"], numNodes = 2
                        resourcesPerNode = {requests = {cpu = "2", memory = "8Gi", "nvidia.com/gpu" = "1"}, limits = {"nvidia.com/gpu" = "1"}}
                        env = [
                            {name = "FORGE_RUN", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/jobset-uid']"}}}
                            {name = "FORGE_RESTART_ATTEMPT", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/restart-attempt']"}}}
                            {name = "FORGE_CHECKPOINT_ROOT", value = "/ckpt/$(FORGE_RUN)"}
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
})

_chart = lambda n: str -> any { [h for h in _out.helm_charts if h.name == n][0] }
assert_kueue_pinned = _chart("kueue").oci == "oci://registry.k8s.io/kueue/charts/kueue" and _chart("kueue").version == "0.21.0" and _chart("kueue").cluster == "k3d-gpu"
assert_kueue_trainjob_integration = "trainer.kubeflow.org/trainjob" in _chart("kueue").values.managerConfig.structuredOverrides.integrations.frameworks
assert_kueue_pods_ready = _chart("kueue").values.managerConfig.structuredOverrides.waitForPodsReady.timeout == "10m" and "enable" not in _chart("kueue").values.managerConfig.structuredOverrides.waitForPodsReady
assert_trainer_pinned = _chart("kubeflow-trainer").version == "2.4.0" and _chart("kubeflow-trainer").namespace == "kubeflow-system"
assert_trainer_labels = _chart("kubeflow-trainer").labels == {"forge.dev/component-owner": "acme.prod", "forge.dev/component": "ml-kubeflow-trainer"}

_obj = lambda kind: str -> any { [m for m in _out.manifests if m.kind == kind][0] }
_tj = _obj("TrainJob")
assert_trainjob_release_stamped = _tj.metadata.labels["app.kubernetes.io/version"] == "v2.0.0" and _tj.metadata.annotations["forge.dev/release"] == "v2.0.0"
assert_trainjob_placed = _tj.metadata.namespace == "ml" and _tj.metadata.labels["forge.dev/cluster"] == "k3d-gpu" and _tj.metadata.labels["forge.dev/workload"] == "train-llama"
assert_trainjob_queue_kept = _tj.metadata.labels["kueue.x-k8s.io/queue-name"] == "team-a"
_env = {e.name: e for e in _tj.spec.trainer.env}
assert_trainjob_run_env = _env["FORGE_RUN"].valueFrom.fieldRef.fieldPath == "metadata.labels['jobset.sigs.k8s.io/jobset-uid']" and _env["FORGE_RESTART_ATTEMPT"].valueFrom.fieldRef.fieldPath == "metadata.labels['jobset.sigs.k8s.io/restart-attempt']"
assert_trainjob_otel_env = _env["OTEL_EXPORTER_OTLP_ENDPOINT"].value.startswith("http://") and _env["OTEL_RESOURCE_ATTRIBUTES"].value == "service.version=v2.0.0"

assert_cluster_scoped_unnamespaced = all k in ["ResourceFlavor", "ClusterQueue", "ClusterTrainingRuntime"] { not _obj(k).metadata.namespace }
assert_local_queue_namespaced = _obj("LocalQueue").metadata.namespace == "ml"

_pvc = _obj("PersistentVolumeClaim")
_pod = _obj("ClusterTrainingRuntime").spec.template.spec.replicatedJobs[0].template.spec.template.spec
assert_checkpoint_claim_placed = _pvc.metadata.namespace == _tj.metadata.namespace and _pvc.metadata.labels["forge.dev/cluster"] == "k3d-gpu"
assert_checkpoint_claim_rwx = _pvc.spec.accessModes == ["ReadWriteMany"] and _pvc.spec.storageClassName == "nfs-rwx" and _pvc.spec.resources.requests.storage == "100Gi"
assert_checkpoint_volume_kept = _pod.volumes == [{name = "checkpoints", persistentVolumeClaim = {claimName = _pvc.metadata.name}}]
assert_checkpoint_mount_kept = _pod.containers[0].name == "node" and _pod.containers[0].volumeMounts == [{name = "checkpoints", mountPath = "/ckpt"}]
assert_checkpoint_run_directory = _env["FORGE_CHECKPOINT_ROOT"].value == "/ckpt/$(FORGE_RUN)" and _tj.spec.trainer.env[0].name == "FORGE_RUN"

_inv = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec.kubernetesInventory
assert_inventory_objects = [o.resource for o in _inv.objects] == ["workloads", "clusterqueues", "localqueues", "jobsets", "trainjobs", "jobs", "pods"]
assert_inventory_quota_nested = _inv.objects[1].lists[0] == {"path": "spec.resourceGroups", "fields": [], "max": 2, "lists": [{"path": "flavors", "fields": ["name"], "max": 4, "lists": [{"path": "resources", "fields": ["name", "nominalQuota", "borrowingLimit", "lendingLimit"], "max": 4}]}]}
