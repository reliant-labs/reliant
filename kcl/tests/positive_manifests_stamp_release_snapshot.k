"""
Positive test — Manifests.stamp_release reads the release's bound pins: a
release_inputs slot declared by tag is stamped with the digest the release
snapshot binds for it (`-D forge_workload_image_digests`, the pins
workload_image_ref_for reads), so a model input resolved at the release cut
is attributed by its digest. With no release named, no version is stamped.
"""
# kcl-args: forge_workload_image_digests="{\"support-assistant\":{\"input:support-assistant\":\"registry.example.com/models/support@sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd\"}}"

import forge
import json

_target = forge.ClusterTarget {
    cluster = "gke-gpu"
    namespace = "ml"
}

_bundle = forge.Bundle {
    project = "acme"
    cluster_target = _target
    manifests = [
        forge.Manifests {
            name = "support-assistant"
            stamp_release = True
            release_inputs = {"input:support-assistant" = "registry.example.com/models/support:v3"}
            objects = [{apiVersion = "serving.kserve.io/v1beta1", kind = "InferenceService", metadata = {name = "support-assistant"}, spec = {}}]
        }
    ]
}

_isvc = [m for m in forge.render(_bundle).manifests if m.kind == "InferenceService"][0]
assert_bound_digest_stamped = json.decode(_isvc.metadata.annotations["forge.dev/release-inputs"]) == {"input:support-assistant" = "sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"}
assert_no_release_no_version = "app.kubernetes.io/version" not in _isvc.metadata.labels and "forge.dev/release" not in _isvc.metadata.annotations
