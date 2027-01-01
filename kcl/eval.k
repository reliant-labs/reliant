"""
Eval suites: the test suite of a model release (docs/proposals/ml-mvp.md §2.5).

    evals = [forge.EvalSuite {
        name = "support-regression"
        eval_set = "oci://registry.example.com/acme/evalsets/support@sha256:…"
        harness = forge.EvalHarness {image = "ghcr.io/acme/support-eval@sha256:…"}
        metrics = [forge.EvalMetric {name = "accuracy", max_regression = 0.01}]
        segments = [forge.EvalSegment {name = "billing-disputes", metrics = ["recall"], max_regression = 0.03, min_samples = 200}]
    }]

An eval suite is display-only: `forge ml eval run` runs its harness as a Job
in the env's cluster against an endpoint, and `forge ml eval check` turns the
candidate's and the baseline's per-item results into a `forge.eval-verdict/v1`
document (exit 0 pass, 1 regressed, 2 not proven). It gates a promotion only
when the env names it: `delivery_policy = forge.DeliveryPolicy {required_gates
= forge.RequiredGates {names = ["eval:support-regression"]}}`, and the deploy
carries the verdict with `--gate verdict.json`.

Empty `Bundle.evals` (the default) renders nothing; a declared suite adds
`output.evals[]` for the CLI to read, and nothing to any cluster.
"""

import regex

_EVAL_SUITE_NAME_RE = r"^[a-z0-9][a-z0-9-]{0,57}$"
_EVAL_METRIC_NAME_RE = r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$"
_EVAL_OCI_DIGEST_RE = r"^oci://[^@\s]+@sha256:[0-9a-f]{64}$"
_EVAL_SHA256_RE = r"^[0-9a-f]{64}$"

schema EvalMetric:
    """One metric an eval suite judges over all of its items.

    A metric regresses only when the candidate's paired drop against the
    baseline exceeds BOTH its confidence interval and `max_regression`
    (decision 51), so noise never blocks a release.
    """
    # The metric's key in each result line's `metrics` object.
    name: str
    # The largest drop (in the metric's own units) that is tolerated even
    # when it is statistically real. 0 fails any significant drop.
    max_regression: float = 0.0
    # False for a metric where lower is better (latency, error rate).
    higher_is_better: bool = True

    check:
        regex.match(name, _EVAL_METRIC_NAME_RE), "EvalMetric.name '${name}' must match ${_EVAL_METRIC_NAME_RE}"
        max_regression >= 0, "EvalMetric '${name}'.max_regression must be >= 0"

schema EvalSegment:
    """A slice of the eval set judged on its own: an aggregate that is flat
    can hide a segment that fell. Any failing segment fails the verdict.

    An item belongs to a segment when its result line lists the segment's
    name in `segments`. A segment with fewer than `min_samples` paired items
    is "not proven" (exit 2), never a pass.
    """
    name: str
    # The metrics judged on this segment. Each takes its direction from the
    # suite metric of the same name, else higher is better.
    metrics: [str]
    max_regression: float = 0.0
    min_samples: int = 30

    check:
        regex.match(name, _EVAL_METRIC_NAME_RE), "EvalSegment.name '${name}' must match ${_EVAL_METRIC_NAME_RE}"
        len(metrics) > 0, "EvalSegment '${name}': name at least one metric to judge"
        isunique(metrics), "EvalSegment '${name}'.metrics names a metric twice"
        all m in metrics { regex.match(m, _EVAL_METRIC_NAME_RE) }, "EvalSegment '${name}'.metrics ${metrics}: every metric must match ${_EVAL_METRIC_NAME_RE}"
        max_regression >= 0, "EvalSegment '${name}'.max_regression must be >= 0"
        min_samples >= 2, "EvalSegment '${name}'.min_samples must be >= 2: a confidence interval needs two paired items"

schema EvalHarness:
    """The customer's evaluator, run by `forge evals run` (`forge ml eval
    run`) as a Kubernetes Job in the env's cluster (decision 52), or, with
    `exec`, as a command on the machine running it (an LLM app's eval in CI:
    docs/proposals/llm-agent-observability.md §6.4). forge passes the
    endpoint and the eval set as env vars: FORGE_EVAL_ENDPOINT,
    FORGE_EVAL_SET, FORGE_EVAL_SET_DIGEST, FORGE_EVAL_SUITE, FORGE_EVAL_MODEL,
    and the subject: FORGE_EVAL_RELEASE, FORGE_EVAL_RELEASE_DIGEST,
    FORGE_EVAL_CHANGE_KEY, FORGE_EVAL_CHANGE_VARIANT. The harness prints its
    `forge.eval-results/v1` JSONL to stdout between the lines
    `=== FORGE-EVAL-RESULTS BEGIN ===` and `=== FORGE-EVAL-RESULTS END ===`.
    """
    # The evaluator image, run as a Job. Exactly one of image and exec.
    image: str = ""
    # The evaluator as an argv run in the project directory, no shell, on
    # the machine running `forge evals run` (a CI step or a laptop). `env`
    # is added to its environment; cluster, namespace and service_account
    # do not apply.
    exec: [str] = []
    command: [str] = []
    args: [str] = []
    env: {str: str} = {}
    # The kube context the Job runs in. UNSET = `--context`, else the
    # kubeconfig's current context.
    cluster?: str
    namespace: str = "default"
    service_account?: str
    timeout_seconds: int = 3600

    check:
        image != "" or len(exec) > 0, "EvalHarness: name the evaluator image, or the command to exec"
        image == "" or len(exec) == 0, "EvalHarness: image runs a Job and exec a local command: set one of them"
        60 <= timeout_seconds <= 86400, "EvalHarness.timeout_seconds ${timeout_seconds} must be 60..86400"
        all k, _v in env { not k.startswith("FORGE_EVAL_") }, "EvalHarness.env: FORGE_EVAL_* is set by forge ml eval run"

schema EvalSuite:
    """A versioned eval set, the harness that scores an endpoint on it, and
    the rule that judges a candidate against a baseline. Set on
    `Bundle.evals`. Its gate name is `eval:<name>`.
    """
    name: str
    # The eval set: an OCI reference BY DIGEST (oci://…@sha256:…), or a path
    # with its `eval_set_sha256`. Candidate and baseline are compared only on
    # the same digest.
    eval_set: str
    eval_set_sha256?: str
    harness: EvalHarness
    metrics: [EvalMetric] = []
    segments: [EvalSegment] = []
    # The two-sided confidence of every interval the verdict computes.
    confidence: float = 0.95

    check:
        regex.match(name, _EVAL_SUITE_NAME_RE), "EvalSuite.name '${name}' must match ${_EVAL_SUITE_NAME_RE} (its gate is eval:<name>)"
        len(metrics) + len(segments) > 0, "EvalSuite '${name}': declare at least one metric or segment to judge"
        isunique([m.name for m in metrics]), "EvalSuite '${name}'.metrics names a metric twice"
        isunique([s.name for s in segments]), "EvalSuite '${name}'.segments names a segment twice"
        0.5 <= confidence < 1, "EvalSuite '${name}'.confidence ${confidence} must be in [0.5, 1)"
        not eval_set.startswith("oci://") or regex.match(eval_set, _EVAL_OCI_DIGEST_RE), \
            "EvalSuite '${name}'.eval_set ${eval_set}: an OCI eval set is pinned by digest (oci://…@sha256:<64 hex>)"
        not eval_set.startswith("oci://") or not eval_set_sha256, "EvalSuite '${name}': eval_set_sha256 is for a path; an OCI eval set carries its digest in the reference"
        eval_set.startswith("oci://") or (eval_set_sha256 and regex.match(eval_set_sha256, _EVAL_SHA256_RE)), \
            "EvalSuite '${name}'.eval_set ${eval_set} is a path: pin it with eval_set_sha256 = \"<64 hex>\""

# The eval set's digest, "sha256:<hex>".
_eval_set_digest = lambda s: EvalSuite -> str {
    "sha256:" + s.eval_set.split("@sha256:")[-1] if s.eval_set.startswith("oci://") else "sha256:" + s.eval_set_sha256
}

_eval_metric_hib = lambda s: EvalSuite, m: str -> bool {
    _m = [x.higher_is_better for x in s.metrics if x.name == m]
    _m[0] if _m else True
}

# output.evals[]: the declared suites, for `forge ml eval` to read.
_eval_render = lambda suites: [EvalSuite] -> [any] {
    [{
        "name": s.name
        "gate": "eval:" + s.name
        "eval_set": s.eval_set
        "eval_set_digest": _eval_set_digest(s)
        "harness": {
            "image": s.harness.image
            "exec": s.harness.exec
            "command": s.harness.command
            "args": s.harness.args
            "env": s.harness.env
            "cluster": s.harness.cluster or ""
            "namespace": s.harness.namespace
            "service_account": s.harness.service_account or ""
            "timeout_seconds": s.harness.timeout_seconds
        }
        "metrics": [{"name": m.name, "max_regression": m.max_regression, "higher_is_better": m.higher_is_better} for m in s.metrics]
        "segments": [{
            "name": g.name
            "metrics": [{"name": m, "higher_is_better": _eval_metric_hib(s, m)} for m in g.metrics]
            "max_regression": g.max_regression
            "min_samples": g.min_samples
        } for g in s.segments]
        "confidence": s.confidence
    } for s in suites]
}
