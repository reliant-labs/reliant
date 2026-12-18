"""
Negative test — a segment needs at least two samples for an interval.
"""

# expect: min_samples must be >= 2

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "evals/support.jsonl"
    eval_set_sha256 = "c" * 64
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1"}
    segments = [forge.EvalSegment {name = "billing", metrics = ["recall"], min_samples = 1}]
}
