"""
Positive test — the deploy/training skill's ledger fence: an ml_ledger_token
ControlPlaneSecret, mounted BY NAME into the training pods only.

WHAT THIS PINS
  * the Secret renders as a record of kind ml_ledger_token with keys token and
    url, never a value, and is not a required secret (a first deploy is never
    blocked on it);
  * the ClusterTrainingRuntime's pod spec keeps the optional directory volume
    (forge.ML_LEDGER_VOLUME, the token key at forge.ML_LEDGER_TOKEN_FILE) and
    its read-only mount at forge.ML_LEDGER_DIR as written;
  * the TrainJob's trainer env keeps a non-secret FORGE_ML_LEDGER_URL available
    at startup and FORGE_ML_LEDGER_TOKEN_FILE beside FORGE_RUN;
  * forge wires the ledger credential into no workload of its own: the api in
    the same namespace gets no ledger volume and no ledger env.
"""

import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml", connected_cluster = "gpu-prod"}
_secret = "reliant-ml-ledger"

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    cluster_target = _gpu
    control_plane_secrets = [forge.ControlPlaneSecret {name = _secret, cluster = _gpu, kind = "ml_ledger_token"}]
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
    manifests = [
        forge.Manifests {
            name = "training-runtime"
            cluster = "k3d-gpu"
            namespace = "ml"
            objects = [{apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "ClusterTrainingRuntime", metadata = {name = "torch-distributed", labels = {"trainer.kubeflow.org/framework" = "torch"}}, spec = {
                mlPolicy = {numNodes = 1, torch = {}}
                template = {spec = {replicatedJobs = [{name = "node", template = {metadata = {labels = {"trainer.kubeflow.org/trainjob-ancestor-step" = "trainer"}}, spec = {template = {spec = {
                    volumes = [
                        {name = "checkpoints", persistentVolumeClaim = {claimName = "training-checkpoints"}}
                        {name = forge.ML_LEDGER_VOLUME, secret = {secretName = _secret, optional = True, items = [{key = "token", path = forge.ML_LEDGER_TOKEN_FILE}]}}
                    ]
                    containers = [{name = "node", image = "pytorch/pytorch:2.15.0-cuda13.4-cudnn9-runtime", volumeMounts = [
                        {name = "checkpoints", mountPath = "/ckpt"}
                        {name = forge.ML_LEDGER_VOLUME, mountPath = forge.ML_LEDGER_DIR, readOnly = True}
                    ]}]}}}}}]}}
            }}]
        }
        forge.Manifests {
            name = "train-llama"
            cluster = "k3d-gpu"
            namespace = "ml"
            stamp_release = True
            objects = [{
                apiVersion = "trainer.kubeflow.org/v1alpha1", kind = "TrainJob"
                metadata = {name = "llama-ft"}
                spec = {
                    runtimeRef = {name = "torch-distributed", kind = "ClusterTrainingRuntime"}
                    trainer = {
                        image = "registry.example.com/acme/train:1", command = ["torchrun", "train.py"], numNodes = 2
                        env = [
                            {name = "FORGE_RUN", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/jobset-uid']"}}}
                            {name = "FORGE_RESTART_ATTEMPT", valueFrom = {fieldRef = {fieldPath = "metadata.labels['jobset.sigs.k8s.io/restart-attempt']"}}}
                            {name = "FORGE_CHECKPOINT_ROOT", value = "/ckpt/$(FORGE_RUN)"}
                            {name = "FORGE_ML_LEDGER_URL", value = "https://admin.reliantapi.com"}
                            {name = "FORGE_ML_LEDGER_TOKEN_FILE", value = forge.ML_LEDGER_DIR + "/" + forge.ML_LEDGER_TOKEN_FILE}
                            {name = "POD_NAMESPACE", valueFrom = {fieldRef = {fieldPath = "metadata.namespace"}}}
                        ]
                    }
                }
            }]
        }
    ]
})

_cps = [s for s in _out.control_plane_secrets if s.name == _secret]
assert_ledger_secret_recorded = len(_cps) == 1 and _cps[0].kind == "ml_ledger_token" and _cps[0].keys == ["token", "url"] and _cps[0].namespace == "ml" and _cps[0].connected_cluster == "gpu-prod"
assert_ledger_secret_not_required = len(_out.required_secrets or []) == 0

_obj = lambda kind: str -> any { [m for m in _out.manifests if m.kind == kind][0] }
_pod = _obj("ClusterTrainingRuntime").spec.template.spec.replicatedJobs[0].template.spec.template.spec
_vol = {v.name: v for v in _pod.volumes}["forge-ml-ledger"]
assert_ledger_volume_optional = _vol.secret.secretName == _secret and _vol.secret.optional == True and _vol.secret.items == [{key = "token", path = "token"}]
_mount = {m.name: m for m in _pod.containers[0].volumeMounts}["forge-ml-ledger"]
assert_ledger_mount_read_only = _mount.mountPath == "/var/run/secrets/forge/ml-ledger" and _mount.readOnly == True

_env = {e.name: e for e in _obj("TrainJob").spec.trainer.env}
assert_ledger_url_at_startup = _env["FORGE_ML_LEDGER_URL"].value == "https://admin.reliantapi.com" and "valueFrom" not in _env["FORGE_ML_LEDGER_URL"]
assert_ledger_token_file = _env["FORGE_ML_LEDGER_TOKEN_FILE"].value == "/var/run/secrets/forge/ml-ledger/token"
assert_run_env_kept = _env["FORGE_CHECKPOINT_ROOT"].value == "/ckpt/$(FORGE_RUN)" and "FORGE_RUN" in _env

_api = [w for w in _out.workloads if w.name == "api"][0]
assert_api_gets_no_ledger = "forge-ml-ledger" not in [v.name for v in (_api.spec.volumes or [])] and "FORGE_ML_LEDGER_TOKEN_FILE" not in [e.name for e in _api.spec.env]
