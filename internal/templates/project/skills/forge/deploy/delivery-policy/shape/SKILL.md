---
name: deploy/delivery-policy/shape
description: How `forge.DeliveryPolicy` is recorded in the release shape — `shape.delivery_policy` in `forge env shape <env> --json`, omitted when every value is the default so declared-defaults and nothing hash the same, bound to the bundle digest, and the Go types `release.ShapeDeliveryPolicy`, `release.DefaultDeliveryPolicy()` and `release.DefaultSelfHostedDeliveryPolicy()`. Use when reading or comparing an env's recorded policy.
---

# The delivery policy in the release shape

`forge env shape <env> --json` shows `shape.delivery_policy`, every control spelled
out with lists sorted. The field is **omitted when every value is the default**,
so an env that declares nothing, and one that spells the defaults out, record the
same shape and hash the same; a reader treats absence as "the defaults", never as
"off". Any non-default value records the whole policy. It rides in the bundle's
config blob, so the policy is bound to the bundle digest it was built into.

The Go type is `release.ShapeDeliveryPolicy`; `release.DefaultDeliveryPolicy()`
is the default a reader resolves absence to (the control-plane default, since the
control plane is the reader), and a test pins it to the KCL defaults.
`release.DefaultSelfHostedDeliveryPolicy()` is the no-control-plane default
(`signing` and `flux_verify` off); a self-hosted env that declares
`forge.DeliveryPolicy {}` records it, so its shape says plainly that nothing is
signed.

A control that a control plane must JUDGE, not merely decode, is sent only to
one that advertises it, and refused (never stripped) for any other:
`required_gates` and `approval_hook` at enforce need `enforces-promotion-checks`,
and `license_gate` (any mode but off) needs `enforces-license-gate`. Likewise
an enforcing `freeze`, soak, approvals rule or `error_budget` needs
`enforces-deploy-freeze`, `enforces-promotion-soak`, `enforces-approvals` or
`enforces-error-budget`.

A control in the shape is recorded, which is not the same as enforced: what
Reliant Cloud enforces today is in `deploy/delivery-policy`. It reads an absent
`vuln_gate` or `provenance_sbom` as `audit` (`deploy/delivery-policy/vuln-gate`).

## Next

- The controls and their defaults: `deploy/delivery-policy`.
