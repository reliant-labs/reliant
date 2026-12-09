"""
Positive test — Manifests.stamp_release: a raw group's objects carry the
release attribution forge puts on its own workloads.

  1. A group with `stamp_release = True` stamps every object with the label
     `app.kubernetes.io/version` and the annotation `forge.dev/release` (the
     release), and `forge.dev/release-inputs` (a JSON {slot: digest} of its
     digest-pinned release_inputs; a tag-only input is left out).
  2. A key the author set on the object wins.
  3. A group without the option is untouched (default off).
"""
# kcl-args: release_version="v1.4.0"

import forge
import json

_target = forge.ClusterTarget {
    cluster = "gke-gpu"
    namespace = "ml"
}

_digest = "sha256:" + "ab" * 32

_bundle = forge.Bundle {
    project = "acme"
    cluster_target = _target
    manifests = [
        forge.Manifests {
            name = "support-assistant"
            stamp_release = True
            release_inputs = {
                "input:support-assistant" = "oci://registry.example.com/models/support@" + _digest
                "input:runtime" = "registry.example.com/vllm:v0.6"
            }
            objects = [
                {apiVersion = "serving.kserve.io/v1beta1", kind = "InferenceService", metadata = {name = "support-assistant"}, spec = {}}
                {apiVersion = "v1", kind = "ConfigMap", metadata = {name = "own", labels = {"app.kubernetes.io/version" = "mine"}, annotations = {"keep" = "me"}}}
            ]
        }
        forge.Manifests {
            name = "plain"
            release_inputs = {"input:x" = "registry.example.com/x@" + _digest}
            objects = [{apiVersion = "v1", kind = "ConfigMap", metadata = {name = "plain"}}]
        }
    ]
}

_out = forge.render(_bundle)
_obj = lambda kind: str, name: str -> any { [m for m in _out.manifests if m.kind == kind and m.metadata.name == name][0] }

_isvc = _obj("InferenceService", "support-assistant")
assert_version_label = _isvc.metadata.labels["app.kubernetes.io/version"] == "v1.4.0"
assert_release_annotation = _isvc.metadata.annotations["forge.dev/release"] == "v1.4.0"
assert_input_digests = json.decode(_isvc.metadata.annotations["forge.dev/release-inputs"]) == {"input:support-assistant" = _digest}
assert_owner_still_stamped = _isvc.metadata.labels["forge.dev/workload"] == "support-assistant"

_own = _obj("ConfigMap", "own")
assert_author_label_wins = _own.metadata.labels["app.kubernetes.io/version"] == "mine"
assert_author_annotations_kept = _own.metadata.annotations["keep"] == "me" and _own.metadata.annotations["forge.dev/release"] == "v1.4.0"

_plain = _obj("ConfigMap", "plain")
assert_default_off_no_label = "app.kubernetes.io/version" not in _plain.metadata.labels
assert_default_off_no_annotations = not _plain.metadata.annotations
