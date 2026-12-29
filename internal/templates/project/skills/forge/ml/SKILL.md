---
name: ml
description: "`forge ml` — ML training and inference in your own clusters: `ml/discover` reads a GPU cluster read-only and proposes the env's ml.k (forge.MLStack), and `ml/eval` judges a model release on an eval suite (forge.EvalSuite, `forge ml eval run|check|record`) and gates a promotion on it through `required_gates`. Load the sub-skill for the verb you are using."
---

# `forge ml`

| Sub-skill | What it covers |
|---|---|
| `ml/discover` | `forge ml discover`: read a GPU cluster read-only through your own kube context and propose the env's `ml.k` (`forge.MLStack`): adopt what runs, install only where a finding calls for it |
| `ml/eval` | `forge ml eval run / check / record`: an eval suite (`Bundle.evals`, `forge.EvalSuite`) run as a Job against an endpoint, a paired per-segment verdict (exit 0 pass, 1 regressed, 2 not proven), and the `eval:<suite>` gate for `delivery_policy.required_gates`; `forge evals` is the same verbs for an LLM app's release or prompt (`observability/ai/evals`) |

Neither needs a control plane: `discover` reads the cluster you can reach and
`eval check` compares two results files. Both are opt-in per env: an env that
declares no `ml_stacks` and no `evals` renders exactly as before.
