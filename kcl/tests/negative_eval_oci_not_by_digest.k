"""
Negative test — an OCI eval set is pinned by digest.
"""

# expect: is pinned by digest

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "oci://registry.example.com/acme/evalsets/support:latest"
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1"}
    metrics = [forge.EvalMetric {name = "accuracy"}]
}
