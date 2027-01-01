---
name: ci/lint-lanes
description: Run part of `forge lint` on purpose — `--lane <name>` runs any lane of the full run alone (flux-safe, kubernetes-inventory, commit-policy, no-dotenv, the sign-up lanes, format, …) exactly as the full run runs it, several under one verdict; `--skip-golangci` runs every other lane without the whole-module golangci-lint, the merge-gate shape beside a changed-package golangci-lint. Use when a gate cannot afford the full lint, or to re-run one lane the verdict named.
---

# A merge gate in minutes: `--skip-golangci` and `--lane`

On a large Go module the whole-module golangci-lint is most of a full
`forge lint`'s wall time, so a merge gate that cannot afford the full run
used to skip the whole-project lanes (flux-safe, kubernetes inventory,
commit policy, no-dotenv, the sign-up lanes, …) with it, and main went red
after a green PR. Run them all without it:

```bash
forge lint --quiet --skip-frontends --skip-golangci   # every other lane, whole project
golangci-lint run ./changed/pkg/...                    # the gate's own changed-package pass
```

`--skip-golangci` deselects every golangci-lint pass (the default pass, the
per-build-tag passes, the typed-config guardrail) and nothing else; like
`--skip-frontends` it is a deliberate choice, named in the verdict as
`skipped (golangci-lint)`, never a lane that could not run. It composes with
`--scope`. Run the full `forge lint` (golangci-lint included) on main.

`--lane <name>` runs any lane of the full run alone, exactly as the full run
runs it, by the name its verdict prints (`--lane flux-safe --lane
kubernetes-inventory`, repeatable or comma-separated, with or without the
`-lint` suffix; `frontend` is its three lanes). Several lanes, and the
targeted flags (`--conventions`), run under one verdict. A named lane runs
even when `--skip` or `lint.lanes` would leave it out; an unknown name is
refused with the full list.
