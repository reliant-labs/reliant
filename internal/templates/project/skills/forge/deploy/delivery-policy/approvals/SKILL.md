---
name: deploy/delivery-policy/approvals
description: `delivery_policy.approvals = forge.Approvals {…}` — how many distinct people must approve a promotion to an env (one-person approval, the two-person rule), who may approve (`approvers`, `approver_roles`), the four-eyes rule (`requester_counts = False`), how long a request stays open (`expires`), rollbacks (`exempt_rollback`), and what forge refuses. Not enforced yet, head count or rules: Reliant Cloud does not advertise `enforces-approvals`; approval_hook is the approval that blocks today.
---

# Approvals

**Not enforced yet.** Reliant Cloud does not judge approvals (it does not
advertise `enforces-approvals`), and forge judges none for an env with no control
plane: neither the head count nor the rules below refuses a promotion. For an
approval that blocks today, use `approval_hook`
(`deploy/delivery-policy/approval-hook`).

`required` counts distinct people, the requester included.

- `required = 1` (the default): **one-person approval.** The requester's own
  authorization is the approval. This is what a single-owner org wants, and what
  Reliant's own prod uses.
- `required = 2` (up to 5): the **two-person rule.** It needs `approvers`: the
  org members who may approve, at least `required` of them, or
  `approver_roles`. Declaring it with neither (or fewer approvers than
  `required` and no roles) is refused at render, because nobody could ever
  satisfy it.

The rules beyond a head count are **declared only** until the env's control
plane advertises `enforces-approvals`. Until then forge refuses to declare any
of them in `enforce` there, and refuses them in any mode to a control plane
that cannot read them. An env with no control plane cannot enforce them at all
(no server can hold a pending approval); ask your own system with
`approval_hook` (`argv`) instead.

```kcl
approvals = forge.Approvals {
    mode = "enforce"
    required = 1
    requester_counts = False        # four eyes: one person OTHER than the requester
    approver_roles = ["admin"]      # every org admin may approve
    expires = "24h"                 # the default
    exempt_rollback = False         # the default
}
```

- `approver_roles`: org roles (`owner`, `admin`) whose members may approve,
  beside the named `approvers`.
- `requester_counts` (default `True`): `False` means the requester's own
  authorization never counts, so `required = 1` means one other person. It
  needs `approvers` or `approver_roles`.
- `expires` (a duration, default `24h`, at most `720h`): how long a pending
  request and its approvals stay open.
- `exempt_rollback` (default `False`): `True` lets a promotion to a release
  this env already ran with a PASS verdict ship without the quorum.

## What forge refuses

| Declared | Why it is refused |
|---|---|
| `required` > 1 with no `approvers` or `approver_roles`, fewer approvers than `required` and no roles, a duplicate, or mode `off` | nobody could satisfy it, or it would never apply |
| `requester_counts = False` with no `approvers` or `approver_roles` | nobody could approve |
| an `approver_roles` entry other than `owner` / `admin`, or an `expires` that is not a duration or is over `720h` | the rule is unreadable |
| the rules in `enforce` on an env with no `control_plane` | no server exists to hold a pending approval; use `approval_hook` with an `argv` |
| the rules in `enforce` to a control plane that does not advertise `enforces-approvals`, or in any mode to one that cannot read them (refused by `forge env deploy`, not at render) | it would admit every promotion the rule refuses; use `audit` until the control plane is upgraded |
