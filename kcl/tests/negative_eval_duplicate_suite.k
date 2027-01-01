"""
Negative test — a suite name (and so its gate) is unique per env.
"""

# expect: Bundle.evals names a suite twice

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "evals/support.jsonl"
    eval_set_sha256 = "c" * 64
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1"}
    metrics = [forge.EvalMetric {name = "accuracy"}]
}

output = forge.render(forge.Bundle {project = "acme", env = "staging", evals = [_s, _s]})
