---
name: ml/eval
description: "Eval suites as a promotion gate: declare `forge.EvalSuite` on the Bundle (`evals`: a versioned eval set by digest, a harness image, metrics with max_regression, segments with min_samples, confidence), run the harness as a Job in the env's cluster with `forge ml eval run <env> --suite <s> --endpoint <url>`, judge candidate against baseline with `forge ml eval check <env> --suite <s> --candidate <f> --baseline <f|env> --json` (exit 0 pass, 1 regressed, 2 not proven), and gate a promotion on it by naming `eval:<suite>` in `delivery_policy.required_gates` and passing the verdict with `forge env deploy <env> <v> --gate verdict.json`. The forge.eval-results/v1 JSONL a harness writes, the forge.eval-verdict/v1 document, the paired t rule (decision 51), the reference harness, and `forge ml eval record`. Use when adding an eval gate to a model release, writing a harness, or reading a verdict."
---

# Eval suites: `forge ml eval`

An eval suite is the test suite of a model release. It is **display-only**
until an env names it as a gate: every declared suite is a line on the
promotion plan (`evals[]`), and it blocks only where `required_gates` names it.

`forge evals run / check / record` is the general verb for the same suites:
it also evaluates an LLM app's release (`--release`) or a Change variant
(`--change key=variant`), runs an `exec` harness here instead of a Job, and
versions datasets (`forge evals dataset digest|add`). Load
`observability/ai/evals` for that side.

```kcl
evals = [forge.EvalSuite {
    name = "support-regression"
    eval_set = "oci://registry.example.com/acme/evalsets/support@sha256:…"   # by digest; or a path + eval_set_sha256
    harness = forge.EvalHarness {image = "ghcr.io/acme/support-eval@sha256:…"}
    metrics = [forge.EvalMetric {name = "accuracy", max_regression = 0.01}]
    segments = [forge.EvalSegment {name = "billing-disputes", metrics = ["recall"], max_regression = 0.03, min_samples = 200}]
    # confidence = 0.95
}]

delivery_policy = forge.DeliveryPolicy {
    required_gates = forge.RequiredGates {names = ["eval:support-regression"]}   # the opt-in, per env
}
```

`EvalMetric.higher_is_better = False` for a metric where lower wins (latency).
A segment's metric takes its direction from the suite metric of the same name.
`EvalHarness` also takes `command`, `args`, `env`, `cluster` (the kube context),
`namespace` (default `default`), `service_account` and `timeout_seconds` (3600).
An empty `evals` renders nothing; a suite renders `output.evals[]` and nothing
into a cluster.

## The loop

```bash
forge ml eval run staging --suite support-regression --endpoint http://support-v14.models:8000/v1 --model support
forge ml eval run prod    --suite support-regression --endpoint http://support-v13.models:8000/v1 --model support
forge ml eval check staging --suite support-regression \
  --candidate .forge/evals/staging/support-regression/latest.jsonl --baseline prod --json > verdict.json
forge env deploy prod v14 --gate verdict.json
```

- `run` applies the harness as a Kubernetes Job (one pod, never retried, bounded
  by `timeout_seconds`) in the harness's `cluster`, else `--context`, else the
  current context. It passes `FORGE_EVAL_ENDPOINT`, `FORGE_EVAL_SET`,
  `FORGE_EVAL_SET_DIGEST`, `FORGE_EVAL_SUITE`, `FORGE_EVAL_MODEL` and
  `FORGE_EVAL_MODEL_DIGEST`, collects the results from the Job's log, refuses
  results on another eval set, saves them to
  `.forge/evals/<env>/<suite>/<run>.jsonl` and `latest.jsonl` (or `--out`), and
  deletes the Job (`--keep` keeps it).
- `check` is local: no control plane, no cluster. `--baseline <env>` reads that
  env's `latest.jsonl`. Exit codes copy `forge obs check`: **0** pass, **1**
  regressed, **2** not proven (or the inputs could not be read).
- The verdict document is a gate named `eval:<suite>`: pass → `passed`,
  regressed → `failed`, not proven → `error`. `--gate-json FILE` writes the gate
  document directly, for `forge gate record --from FILE`.

## The rule (decision 51)

Per item, Δ = candidate − baseline, over items both results carry. For the
aggregate and each segment, the interval is a paired Student t interval of
mean(Δ) at `confidence` (closed form, so the same files always give the same
verdict). A metric **regresses** only when the interval lies wholly on the
wrong side of zero AND the drop exceeds `max_regression`. Any regressed scope
fails the verdict. **Not proven**: a segment with fewer than `min_samples` paired
items (the aggregate needs 2), results on different eval-set digests (or not the
suite's), items on one side only, or a metric on one side only.

| Scope | Metric | baseline | candidate | Δ | 95% CI | Verdict |
|---|---|---|---|---|---|---|
| all items (n = 5,120) | accuracy | 0.874 | 0.876 | +0.002 | [−0.006, +0.010] | pass |
| segment billing-disputes (n = 412) | recall | 0.91 | 0.78 | −0.131 | [−0.164, −0.098] | **regressed** |

## The results a harness writes: `forge.eval-results/v1`

JSONL on stdout, between two marker lines:

```
=== FORGE-EVAL-RESULTS BEGIN ===
{"schema":"forge.eval-results/v1","suite":"support-regression","eval_set_digest":"sha256:…","model_digest":"sha256:…","model":"support"}
{"item_id":"q-0001","segments":["billing-disputes"],"metrics":{"accuracy":1,"recall":0},"output":"…"}
=== FORGE-EVAL-RESULTS END ===
```

The header names the eval-set digest (required) and the model. Each item has a
unique `item_id`, its `segments`, and numeric `metrics`; other keys are yours and
ignored. Samples and outputs stay in your cluster and bucket.

A reference harness (Python, standard library, exact match against an
OpenAI-compatible `/v1/completions`, ten items) is in forge's repository at
`internal/mleval/testdata/harness/`, with its Dockerfile.

## The verdict: `forge.eval-verdict/v1`

`schema`, `ok`, `exit_code`, `error`, `gate`, `env`, `suite`, `verdict`
(`pass` | `regressed` | `not_proven`), `reason`, `method` (`paired-t`),
`confidence`, `eval_set_digest`, `candidate` / `baseline` (`results`,
`model_digest`, `model`, `eval_set_digest`, `items`), `unpaired`
(`candidate_only`, `baseline_only`), `scopes[]` (`scope`, `segment`, `metric`,
`higher_is_better`, `n`, `candidate_mean`, `baseline_mean`, `delta`, `ci_low`,
`ci_high`, `max_regression`, `min_samples`, `verdict`, `reason`), `failing[]`
(`segment/metric`), `warnings[]` (segments the results tag but the suite never
declares).

## Recording

`forge ml eval record <env> --verdict verdict.json [--samples-uri gs://…]` sends
the verdict to the env's control plane against the candidate's model digest
(only the samples' URI is stored). A control plane without eval recording
answers exit 2; `check` and the gate never need it.
