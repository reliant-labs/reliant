---
name: deploy/delivery-policy/required-gates
description: Require named checks before promotion — configuration, gate results, reserved names and refusal exit codes.
---

# Required gates

```kcl
delivery_policy = forge.DeliveryPolicy {
    required_gates = forge.RequiredGates {names = ["e2e", "security-scan"]}   # mode defaults to "enforce"
}
```

The pipeline runs its checks and hands their results to the promote:

```bash
forge env deploy prod "$VERSION" --yes \
  --gate name=e2e,status=passed --gate scan.json   # scan.json: a check's JSON verdict document
```

| the promotion carries | refusal (exit) |
|---|---|
| every named gate, each `passed` | admitted; a `required_gates` gate is recorded on the promotion |
| a named gate `failed`, `error` or `skipped` | `required_gate_failed` (1) |
| no gate of a name | `required_gate_missing` (4) |

Every gate of a name must be `passed`: a failing run beside a passing one is a
failure on the record the promotion freezes. `audit` admits and records what
enforce would refuse. The names `health_gate`, `required_gates` and
`approval_hook` are the ledger's own and cannot be required or supplied.

Any command as a gate: `deploy/gate-run`.

Enforcement locations and capability requirements: `deploy/delivery-policy`.
