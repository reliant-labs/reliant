---
name: deploy/delivery-policy/approval-hook
description: Configure delivery_policy.approval_hook — the approval request/response contract, URL versus argv execution, fail-closed refusals and audit mode. Use when connecting a change board, ticketing workflow, Slack bot or script to promotion approval.
---

# The approval hook

Plug in your own approval system: a change board, a ticketing workflow, a
Slack bot, a script.

```kcl
approval_hook = forge.ApprovalHook {url = "https://approvals.acme.dev/forge"}   # timeout_seconds = 10
approval_hook = forge.ApprovalHook {argv = ["./scripts/approve.sh"]}            # an env with no control plane
```

Before the promotion is written, the hook is sent a `forge.approval-request/v1`
document — `env`, `release`, `from_env`, `commit`, `promoter`, the promotion's
`gates` (including the `required_gates` verdict) and `note` — as the POST body
of a `url` or the stdin of an `argv`, and answers:

```json
{"decision": "approve", "reason": "CAB-1234 approved", "url": "https://approvals.acme.dev/r/1234"}
```

(the response body, or the command's stdout; an `argv` that exits 0 with no
output approves, and one that exits non-zero denies with its stderr as the reason).

| the hook | refusal (exit) |
|---|---|
| `approve` | admitted; an `approval_hook` gate is recorded with the answer and its url |
| `deny` | `approval_denied` (4) |
| `pending` | `approval_pending` (4): approve it in your system, then retry the same command |
| times out (`timeout_seconds`, 1..60), fails, answers non-2xx or unreadable | `approval_denied` (4): it fails closed |

An approval that takes a person longer than a request should answer `pending`
and let the pipeline retry. `--yes` never answers for the hook, and there is no
override flag: the hook IS the approval. `audit` asks, records and admits.

**Where it runs.** For an env with a control plane, the control plane asks the
`url` (https, on the public internet; redirects are not followed) before its
promotion transaction, and the transaction refuses a promotion the hook did not
approve, so no client can skip it. `argv` is refused at render there: an answer
collected on a laptop is one a caller could skip. For an env with no control
plane the ledger is forge's, so forge asks, before its write. A run that writes
nothing (`--plan`, `--plan-only`, `--dry-run`) does not ask.

The request is not signed yet: treat it as a question, and decide from your own
system's state, not from anything the request claims.
