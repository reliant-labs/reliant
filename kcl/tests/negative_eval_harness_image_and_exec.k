"""
Negative test — a harness is a Job image or a local command, never both.
"""

# expect: set one of them

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "oci://registry.example.com/acme/evalsets/support@sha256:" + "a" * 64
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1", exec = ["python", "eval.py"]}
    metrics = [forge.EvalMetric {name = "accuracy"}]
}
