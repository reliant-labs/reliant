"""
Positive test — eval suites are additive and projected.

An env that declares no eval suite renders byte-identically to one with
`evals = []`, and a declared suite adds only `output.evals[]` (gate name,
eval-set digest, the harness and the judging rule): nothing reaches a cluster.
"""

import json
import forge
import forge.workloads as fw

_c = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme"}
_oci = "oci://registry.example.com/acme/evalsets/support@sha256:" + "a" * 64

_base = lambda evals: any -> any {
    forge.Bundle {
        project = "acme"
        env = "staging"
        workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", ports = [fw.Port {name = "http", port = 8080}], runtime = forge.OnCluster {target = _c}}]
        if evals != None:
            evals = evals
        delivery_policy = forge.DeliveryPolicy {required_gates = forge.RequiredGates {names = ["eval:support-regression"]}}
    }
}

_suite = forge.EvalSuite {
    name = "support-regression"
    eval_set = _oci
    harness = forge.EvalHarness {image = "ghcr.io/acme/support-eval:1", args = ["--k", "1"]}
    metrics = [forge.EvalMetric {name = "accuracy", max_regression = 0.01}, forge.EvalMetric {name = "latency_ms", max_regression = 50, higher_is_better = False}]
    segments = [forge.EvalSegment {name = "billing-disputes", metrics = ["recall", "latency_ms"], max_regression = 0.03, min_samples = 200}]
}
_path_suite = forge.EvalSuite {
    name = "smoke"
    eval_set = "evals/smoke.jsonl"
    eval_set_sha256 = "b" * 64
    harness = forge.EvalHarness {image = "ghcr.io/acme/eval:1"}
    metrics = [forge.EvalMetric {name = "exact_match"}]
}

_without = forge.render(_base(None))
_empty = forge.render(_base([]))
_with = forge.render(_base([_suite, _path_suite]))

_drop = lambda out: any -> any {
    {k: v for k, v in out if k != "evals"}
}

assert_empty_is_identical = json.encode(_without) == json.encode(_empty)
assert_no_key = "evals" not in _without
assert_lowers_to_nothing = json.encode(_drop(_with)) == json.encode(_without)
assert_gate = [e.gate for e in _with.evals] == ["eval:support-regression", "eval:smoke"]
assert_oci_digest = _with.evals[0].eval_set_digest == "sha256:" + "a" * 64
assert_path_digest = _with.evals[1].eval_set_digest == "sha256:" + "b" * 64
assert_segment_direction = [m.higher_is_better for m in _with.evals[0].segments[0].metrics] == [True, False]
assert_harness = _with.evals[0].harness.namespace == "default" and _with.evals[0].harness.timeout_seconds == 3600
assert_confidence = _with.evals[0].confidence == 0.95

# An LLM app's suite: the harness is a command forge execs, not an image.
_exec_suite = forge.EvalSuite {
    name = "support-llm"
    eval_set = "evals/support.jsonl"
    eval_set_sha256 = "c" * 64
    harness = forge.EvalHarness {exec = ["python", "evals/support.py"]}
    metrics = [forge.EvalMetric {name = "helpfulness"}]
}
_with_exec = forge.render(_base([_exec_suite]))
assert_exec = _with_exec.evals[0].harness.exec == ["python", "evals/support.py"] and _with_exec.evals[0].harness.image == ""
assert_image_exec_empty = _with.evals[0].harness.exec == []
