"""
Positive test — forge.Model is additive, and a Manifests release input
`model:<name>` resolves to the model's digest-pinned modelcar image.
"""

import json
import forge

_t = forge.ClusterTarget {cluster = "gke_acme_us-central1_gpu", namespace = "ml"}
_model = forge.Model {
    name = "support-assistant"
    ref = "registry.example/acme/models/support-assistant@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    modelcar = "registry.example/acme/modelcars/support-assistant@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
    contract = "openai-chat"
}
_base = lambda models: any -> any {
    forge.Bundle {
        project = "acme"
        env = "prod"
        cluster_target = _t
        manifests = [forge.Manifests {
            name = "support-assistant"
            release_inputs = {"input:support-assistant": "model:support-assistant", "container:other": "model:latest"}
            objects = [{apiVersion = "v1", kind = "ConfigMap", metadata.name = "x"}]
        }]
        if models != None:
            models = models
    }
}

_without = forge.render(_base(None))
_empty = forge.render(_base([]))
_with = forge.render(_base([_model]))

assert_empty_is_identical = json.encode(_without) == json.encode(_empty)
assert_no_models_key = "models" not in _without
assert_unresolved_without_models = _without.release_manifest_consumers[0].release_inputs["input:support-assistant"] == "model:support-assistant"
assert_resolves_to_modelcar = _with.release_manifest_consumers[0].release_inputs["input:support-assistant"] == "registry.example/acme/modelcars/support-assistant@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
assert_undeclared_name_kept = _with.release_manifest_consumers[0].release_inputs["container:other"] == "model:latest"
assert_models_projected = _with.models == [{"name": "support-assistant", "ref": "registry.example/acme/models/support-assistant@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "modelcar": "registry.example/acme/modelcars/support-assistant@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "contract": "openai-chat"}]

# One definition (_manifest_group_resolved) feeds the release entity and the
# raw-manifest path; with models the objects are unchanged (S1's stamp reads
# the resolved inputs), and without them the whole render is byte-identical.
assert_entity_resolved_once = all k, v in _with.release_manifest_consumers[0].release_inputs { not v.startswith("model:support") }
