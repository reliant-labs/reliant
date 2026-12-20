"""
Negative test — a path eval set needs its sha256.
"""

# expect: pin it with eval_set_sha256

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "evals/support.jsonl"
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1"}
    metrics = [forge.EvalMetric {name = "accuracy"}]
}
