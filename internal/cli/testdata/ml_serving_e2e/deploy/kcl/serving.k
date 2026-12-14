"""
What both envs of the ml-serving e2e serve: facebook/opt-125m behind KServe
(Standard mode) on CPU vLLM, delivered as an OCI modelcar.

ml_serving_k3d_e2e_test.go writes this file with every @@NAME@@ replaced.
"""

import forge

CLUSTER = "k3d-@@CLUSTER@@"



FORGE_CLUSTER = forge.Cluster {
    name = "@@CLUSTER@@"
    config = "deploy/k3d-@@CLUSTER@@.yaml"
}

# The ModelPack (the model's identity, printed by `forge ml model push`) and
# the modelcar image KServe mounts, both by digest.
MODEL = forge.Model {
    name = "opt"
    ref = "@@MODELPACK_REF@@"
    modelcar = "@@MODELCAR_REF@@"
}

# KServe Standard mode needs cert-manager (its webhook certificate) and its
# CRDs. Decision 45: a forge.Install of each pinned chart, no typed kinds.
STACK = forge.MLStack {
    cluster = forge.ClusterTarget {cluster = CLUSTER, namespace = "forge-ml"}
    serving = [
        forge.Install {
            kind = "cert-manager"
            chart = forge.HelmChart {
                name = "cert-manager", oci = "oci://quay.io/jetstack/charts/cert-manager"
                version = "v1.21.3", namespace = "cert-manager"
                values = {"crds": {"enabled": True}}
            }
        }
        forge.Install {
            kind = "kserve-crd"
            chart = forge.HelmChart {
                name = "kserve-crd", oci = "oci://ghcr.io/kserve/charts/kserve-crd"
                version = "v0.21.0", namespace = "kserve"
            }
        }
        forge.Install {
            kind = "kserve"
            chart = forge.HelmChart {
                name = "kserve", oci = "oci://ghcr.io/kserve/charts/kserve-resources"
                version = "v0.21.0", namespace = "kserve"
                values = {"kserve": {"controller": {"deploymentMode": "Standard"}, "storage": {"enableModelcar": True}}}
            }
        }
    ]
}

_release = str(option("release_version")) if option("release_version") else ""

_runtime = {
    apiVersion = "serving.kserve.io/v1alpha1"
    kind = "ServingRuntime"
    metadata = {name = "vllm-cpu"}
    spec = {
        supportedModelFormats = [{name = "vllm", autoSelect = True}]
        protocolVersions = ["v2"]
        containers = [{
            name = "kserve-container"
            # By tag: the test imports this image into the k3d node (a 7 GB
            # pull per run is not the subject), and an imported image keeps
            # its tag but not its registry digest.
            image = "@@VLLM_IMAGE@@"
            imagePullPolicy = "IfNotPresent"
            args = ["/mnt/models", "--served-model-name", "opt", "--port", "8080",
                    "--dtype", "float32", "--max-model-len", "@@MAX_MODEL_LEN@@",
                    # No torch.compile warm-up: on CPU it costs ~10 min of start.
                    "--enforce-eager"]
            env = [
                {name = "VLLM_CPU_KVCACHE_SPACE", value = "1"}
                {name = "HOME", value = "/tmp"}
                {name = "HF_HOME", value = "/tmp/hf"}
                {name = "HF_HUB_OFFLINE", value = "1"}
                # ml-mvp §2.3: forge stamps the objects, not an arbitrary CRD's
                # pod template, so the predictor names its own release.
                {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.name=opt,service.version=" + _release}
            ]
            ports = [{containerPort = 8080, protocol = "TCP"}]
            readinessProbe = {httpGet = {path = "/health", port = 8080}, periodSeconds = 5, failureThreshold = 720}
            resources = {requests = {cpu = "1", memory = "2Gi"}, limits = {cpu = "6", memory = "6Gi"}}
            # vLLM's engine opens a shared-memory message queue; the
            # container default of 64Mi kills it at start.
            volumeMounts = [{name = "dshm", mountPath = "/dev/shm"}]
        }]
        volumes = [{name = "dshm", emptyDir = {medium = "Memory", sizeLimit = "2Gi"}}]
    }
}

_isvc = {
    apiVersion = "serving.kserve.io/v1beta1"
    kind = "InferenceService"
    metadata = {
        name = "opt"
        annotations = {"serving.kserve.io/deploymentMode" = "Standard"}
    }
    spec.predictor = {
        minReplicas = 1
        maxReplicas = 1
        model = {
            modelFormat.name = "vllm"
            runtime = "vllm-cpu"
            storageUri = "oci://" + MODEL.modelcar
        }
    }
}

# An env's serving group: the customer's own YAML, linked to the model by
# release_inputs and stamped with the release (S1).
serving = lambda namespace: str -> forge.Manifests {
    forge.Manifests {
        name = "opt"
        cluster = CLUSTER
        namespace = namespace
        stamp_release = True
        release_inputs = {"input:opt" = "model:opt"}
        objects = [_runtime, _isvc]
        telemetry = [forge.Telemetry {
            service_name = "opt"
            selector = {"serving.kserve.io/inferenceservice" = "opt"}
            metrics = [forge.MetricsScrape {port = 8080, allow = "^vllm:.*"}]
        }]
    }
}

# The eval suite (S4): exact match on a tiny local dataset in two segments.
# A "long" prompt needs more context than the regressed candidate serves.
EVALS = [forge.EvalSuite {
    name = "opt-exact"
    eval_set = "evals/dataset.jsonl"
    eval_set_sha256 = "@@EVAL_SET_SHA256@@"
    harness = forge.EvalHarness {
        image = "@@HARNESS_REF@@"
        namespace = "default"
        timeout_seconds = 1800
    }
    metrics = [forge.EvalMetric {name = "exact_match", max_regression = 0.05}]
    segments = [
        forge.EvalSegment {name = "short", metrics = ["exact_match"], max_regression = 0.05, min_samples = 3}
        forge.EvalSegment {name = "long", metrics = ["exact_match"], max_regression = 0.05, min_samples = 3}
    ]
}]
