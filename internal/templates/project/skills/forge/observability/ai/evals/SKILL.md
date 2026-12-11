---
name: observability/ai/evals
description: "Offline evals for an LLM app with `forge evals run / check / record`: one eval suite (`forge.EvalSuite`) judges a release or a Change variant (a prompt) against a baseline on a versioned dataset, per item, and its `eval:<suite>` gate is shown on every promotion plan and blocks only where the env names it in `required_gates`. Datasets as versioned items (`forge evals dataset digest|add`), an exec harness for CI, the subject flags (`--release`, `--change key=variant`). Use when adding an eval to an LLM app, gating a prompt or release on it, or growing a dataset."
---

# Offline evals for an LLM app: `forge evals`

One evals model serves models and LLM apps: the suite, the per-item results,
the paired verdict and the `eval:<suite>` gate are `ml/eval`'s. What an LLM app
adds is **what** a run evaluated (its subject) and **where** the harness runs.

| Subject | Flag on `run` | Recorded as |
|---|---|---|
| a model | `--model-digest sha256:…` | `model` |
| a release (the app at a digest) | `--release v1.5.0 [--release-digest sha256:…]` | `release` |
| a Change variant (a prompt) | `--change support-system-prompt=v4` (with `--release`) | `change_variant` |

`run` passes the subject to the harness (`FORGE_EVAL_RELEASE`,
`FORGE_EVAL_RELEASE_DIGEST`, `FORGE_EVAL_CHANGE_KEY`,
`FORGE_EVAL_CHANGE_VARIANT`) and writes it into the results' header; results
whose header names another subject are refused. `check` carries both sides'
subjects into the verdict (`candidate.subject`, `baseline.subject`) and its
gate's details.

## The suite: an exec harness and a dataset

```kcl
evals = [forge.EvalSuite {
    name = "support"
    eval_set = "evals/support.jsonl"                 # a dataset in the repo
    eval_set_sha256 = "<forge evals dataset digest>" # its version
    harness = forge.EvalHarness {exec = ["python", "evals/support.py"]}   # runs here (CI), no shell
    metrics = [forge.EvalMetric {name = "helpfulness", max_regression = 0.02}]
    segments = [forge.EvalSegment {name = "billing", metrics = ["helpfulness"], min_samples = 30}]
}]
```

`harness.exec` runs the command in the project directory on the machine
running `forge evals run`; `harness.image` runs a Job in the env's cluster
(`ml/eval`). Set exactly one. Before an exec harness runs, a path eval set in
the project is checked against `eval_set_sha256`: an edited dataset is refused
until it is re-pinned.

The harness runs your app's task over each item (your code, your model calls,
your traces: forge never calls a model) and prints `forge.eval-results/v1`
JSONL between the result markers (`ml/eval`, "The results a harness writes").
Scores come from your scorers, including LLM judges you run yourself.

## Datasets: versioned items

A dataset is JSONL: an optional `{"schema":"forge.eval-dataset/v1","name":…}`
header, then one item per line with a unique `item_id`, an `input` (a string,
messages, variables), an optional `expected`, `metadata`, `segments`, and a
`source` (`file`, `api`, `trace:<id>`). Its version is the sha256 of its
bytes.

```bash
forge evals dataset digest evals/support.jsonl            # validate; print the eval_set_sha256 to pin
forge evals dataset add evals/support.jsonl --id q-0412 \
  --input '{"messages":[{"role":"user","content":"refund?"}]}' --expected 'Refunds take 5 days' \
  --segment billing --source trace:4bf92f35…               # append; print the new version
```

`add` appends and never rewrites: an existing `item_id` is refused, so earlier
results stay comparable. Re-pin `eval_set_sha256` after an add. Items from
production traces need content capture (the trace's messages); until it is on
for the env, copy the input in by hand.

## The loop

```bash
forge evals run staging --suite support --release v1.5.0 --change support-system-prompt=v4
forge evals run staging --suite support --release v1.4.0 --out base.jsonl     # or a saved env baseline
forge evals check staging --suite support \
  --candidate .forge/evals/staging/support/latest.jsonl --baseline base.jsonl --json > verdict.json
forge env deploy prod v1.5.0 --gate verdict.json
forge evals record prod --verdict verdict.json --release v1.5.0
```

`check` exits 0 pass, 1 regressed, 2 not proven, with no control plane and no
cluster. `record --release` files a verdict against the release when its
candidate named none (and refuses one evaluated as another release).

## On the promotion plan (display first)

Every declared suite is a line on `forge env deploy`'s plan (`evals[]` in
`--json`): its gate, its weight, and the verdict the promotion carries.

```
  evals     eval:support display only (not in delivery_policy.required_gates) — passed: eval support passed: …
```

It blocks only where the env opts in, per env:

```kcl
delivery_policy = forge.DeliveryPolicy {
    required_gates = forge.RequiredGates {names = ["eval:support"]}   # mode = "audit" records and admits
}
```

An env whose control plane judges its promotions (hosted) enforces
`required_gates` there; its plan shows no eval section.

`forge ml eval run|check|record` is the same verbs for a model release, with
`--endpoint` required on `run`.
