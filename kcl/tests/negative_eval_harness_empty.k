"""
Negative test — a harness names an image or a command to exec.
"""

# expect: name the evaluator image, or the command to exec

import forge

_s = forge.EvalSuite {
    name = "support"
    eval_set = "oci://registry.example.com/acme/evalsets/support@sha256:" + "a" * 64
    harness = forge.EvalHarness {}
    metrics = [forge.EvalMetric {name = "accuracy"}]
}
