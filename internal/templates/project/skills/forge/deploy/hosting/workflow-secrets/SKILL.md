---
name: deploy/hosting/workflow-secrets
description: Grant, inspect and revoke Reliant workflow access to hosted secrets without exposing their values.
---

# Secrets a Reliant workflow uses: access lists

A hosted secret is opaque and write-only, and it carries an **access list**: the
principals allowed to use it. A Reliant workflow uses a secret by declaring it
(top-level `secrets: {NAME: {environment: <project>/<env>}}`) and writing
`{{ secrets.NAME }}` in an `http/request@1` header; the control plane
substitutes the value when the request is sent, so the value never reaches the
workflow, its logs or the model. It does so only if the workflow is on the
list. The list names no destination, path or step: it answers "may this workflow
use this secret", and what the credential can do is the receiving app's call.

```bash
forge secret set    --env staging TRADER_KEY                     # the value, on stdin
forge secret allow  --env staging --workflow trader-bot --project <reliant project id> TRADER_KEY
forge secret access --env staging [TRADER_KEY] [--json]          # who may use it
forge secret deny   --env staging --workflow trader-bot --project <reliant project id> TRADER_KEY
forge secret list   --env staging                                # each secret's access beside its version
```

- `--workflow` is the workflow's name (its `.reliant/workflows/<name>.yaml`);
  any run or trigger of it is covered. `--project` is the Reliant project id
  that owns it: find it with `reliant project list` (the row whose PATH is the
  checkout holding the workflow). forge never guesses it.
- `allow` and `deny` are idempotent. Only an org owner or admin edits a list
  (a machine token with no acting user is refused; a protected env asks for
  step-up). The control plane's refusal is printed as sent.
- A run denied for lack of access names this command in its error.
- Hosted envs only: a `forge.FileSecrets` store has no access list, and these
  commands say so. Workloads keep receiving secrets through `managedSecret` /
  `config_secrets`; access lists govern workflows.

## Asking instead of granting: credential requests

An agent, a workflow or anyone without the admin role **requests** access; an
org owner or admin **approves** it from their own terminal, authenticated as a
person. A request carries no value and grants nothing until then.

```bash
# GRANT: put the workflow on NAME's access list, bound to its definition and hosts
forge secret request --env prod --workflow crm-sync --project <id> \
    --workflow-ref .reliant/workflows/crm-sync.yaml --host api.attio.com ATTIO_SECRET
# MINT: the control plane mints a control-plane token with these scopes into NAME,
# grants it, and rotates it every two thirds of --ttl-days (default 30) with no new approval
forge secret request --env prod --workflow growth-review --project <id> \
    --workflow-ref .reliant/workflows/growth-review.yaml --host api.reliantlabs.io \
    --scopes obs:read,deploy:read CP_READ
forge secret requests --env prod [--status pending] [--json]   # newest first
forge secret requests --env prod --approve <id> [--reviewed-digest wfc1:...]   # a person only
forge secret requests --env prod --deny <id> --note "..." | --cancel <id>
```

- Filing is idempotent; a pending request expires after 7 days.
- Deciding is a person's act (owner or admin, secret:write, step-up on a
  protected env): a token is refused and the CLI exits 9, so an agent files
  and stops. Hand the person the request ID and environment, never ask for
  their credential or code. In their own terminal outside agent/CI credential
  overrides, the person runs `forge login`, then
  `forge secret requests --env <env> --id <id>` to review the workflow, hosts,
  scopes and digest. They run
  `forge secret requests --env <env> --approve <id> --reviewed-digest <digest>`
  (omit the digest flag if unbound), or `--deny <id>`. On a protected env,
  add `--step-up`: it emails a one-time code and prompts for it locally.
  The code must never be passed through an agent.
- A deployment declares a minted token instead of requesting one by hand:
  `forge.GeneratedSecret {kind = "access_token", scopes = [...]}` in a
  `forge.StoreSource.generate` on a `forge.HostedStore`, never pinned. forge
  never generates one locally; the control plane mints it on approval.
