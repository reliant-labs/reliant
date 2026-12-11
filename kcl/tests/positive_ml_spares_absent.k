"""
Positive test — a stack without spares renders no spare object and no
ml_spares key, so an env without renders as before; a standby spare alone
adds only its output.ml_spares entry.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

_none = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}}]
})
_standby = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, spares = [forge.Spares {standby_selector = {"pool" = "spare"}, nodes = 2}]}]
})

assert_no_key = "ml_spares" not in _none
assert_no_objects = len([m for m in _none.manifests if m.metadata.labels and m.metadata.labels["forge.dev/component"] == "ml-spare"]) == 0
assert_standby_renders_nothing = _standby.manifests == forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu}]
}).manifests
assert_standby_entry = _standby.ml_spares == [{"cluster": "gke_acme_h100", "kind": "standby", "queue": "", "namespace": "", "selector": {"pool": "spare"}, "nodes": 2, "prepull": False, "image": ""}]
