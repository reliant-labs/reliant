---
name: deploy/protection
description: Access protection for hosted URLs — `forge.Protection` on a workload's or frontend's `forge.OnHosted` binding (team sign-in, bypass tokens, a shared password), the gate a preview records without declaring one, what the render and the release shape record, and what to rely on — the gate only with a control plane that advertises `enforces-protection`; without that, neither the gate nor an open URL.
---

# Access protection for hosted URLs

`forge.Protection` declares a gate for a hosted workload's or frontend's
platform URL: who may load it before your app sees the request. **Rely on it only
with a control plane that advertises `enforces-protection`** (below). It is
declared per env, on the binding's `forge.OnHosted`:

```kcl
# deploy/kcl/staging/main.k
_hosted_frontend(_web_frontend) | {runtime = forge.OnHosted {protection = forge.Protection {}}}

# a shared password instead of (or beside) team sign-in
_hosted_frontend(_web_frontend) | {runtime = forge.OnHosted {protection = forge.Protection {
    modes = ["org_members", "password"]
    password = forge.ManagedSecret {name = "STAGING_PASSWORD"}   # forge secret set --env staging STAGING_PASSWORD
    exempt_paths = ["/webhooks/stripe"]
}}}

# explicitly public (what a preview needs to opt out of its default)
_hosted(_api) | {runtime = forge.OnHosted {protection = forge.Protection {modes = []}}}
```

## What you can rely on

forge validates the declaration, resolves it, prints it on `forge env render`
and records it in the release shape (`protection`). What happens then is the
control plane's part:

| The control plane | The URL of a binding with a gate |
|---|---|
| advertises `enforces-protection` | served only past the gate |
| decodes the gate (`shape-protection`) but does not advertise that | **not promised either way**: it may turn a visitor away, and it may not |
| does not decode it | public: forge sends the release without the gate |

Reliant Cloud does not advertise `enforces-protection` yet. Until it does:

- **Do not use the gate to keep something private**, and never tell a user that a
  hosted URL is protected because a gate is declared or recorded. Put the page
  behind the app's own sign-in, or run it on a cluster of yours behind your own
  access proxy.
- **Do not count on the URL being open either.** Where the gate is applied, a
  browser is sent to the platform's sign-in and any other request (a CI job, a
  webhook, an uptime check) gets a 401. A URL that anyone must be able to load
  declares `modes = []`.

A binding with no gate is public everywhere.

The live sign-in gate in Reliant Cloud today is the **workspace port gate**: a
Reliant workspace's port previews (a dev server running in a workspace) are
owner- or org-only by default. That gate is not this one, and it does not
cover deployments.

## The fields

| Field | Default | Meaning |
|---|---|---|
| `modes` | `["org_members", "bypass_token"]` | the alternatives that admit a visitor; any one suffices. `[]` is an explicit "public" |
| `password` | unset | a `forge.ManagedSecret` in the env's secret store; required exactly when `modes` has `"password"`, never optional |
| `exempt_paths` | `[]` | path prefixes served without the gate (webhook receivers, `/.well-known`); never `/` |
| `session_hours` | `168` | how long a visitor stays admitted after passing the gate, 1..720 |

The modes:

- `org_members`: signed in to the platform as a member of the org that owns
  the env.
- `bypass_token`: a token minted for this env, for CI, end-to-end tests,
  webhooks and uptime probes.
- `password`: a shared password. Its value lives in the env's secret store,
  never in KCL. On Reliant Cloud it is a paid-plan feature.

## Tokens and links that pass the gate

For a gate whose modes include `bypass_token`:

```bash
forge login                                                   # the person, once
forge env access share <env> https://<host>/pricing           # a link for someone without an account
forge env access token create <env> --name "e2e in CI"        # a token for CI, tests or a webhook
forge env access token rotate <env> <id> --grace 24h          # replace one; the old one works on for a while
forge env access list <env>                                   # what exists and when it ends
forge env access revoke <env> <id>                            # end one at once
```

- A link works for 24 hours by default (`--for`, at most 7 days), a token for 90
  days (at most 365). `--for never` makes a token without an end: it keeps working
  after the person who made it loses their access. `list` marks those `NO END`.
- A link starts at one page but is not limited to it: like a token, it opens
  everything behind the env's gate until it ends.
- `revoke` refuses every new request at once, also from browsers the link had let
  in. What a browser has loaded stays there, and a connection that is already open
  (a WebSocket) lasts until it closes.
- The token or link is printed once, by the command that makes it. Put a token
  straight into the secret store of what uses it, never in KCL, code or a chat. It is
  sent as the `X-Reliant-Protection-Bypass` header.
- **Making one is a person's act.** `share`, `token create` and `token rotate` are
  refused to a machine credential, which includes the sign-in Reliant gives an
  agent's forge: exit 9, with the commands to run. Give those to the user, who
  runs them with standalone forge in their own terminal, and do not ask them to
  paste the token into the chat. Where agents work on the same computer, they
  run `forge logout` afterwards. `list` and `revoke` work from an agent's forge too.

## Where it attaches

Only a binding with a platform URL has a gate:

- every hosted frontend (`forge.Frontend` on `forge.OnHosted`);
- every hosted workload that exposes a port (`fw.Port {..., expose = True}`).
  A hosted workload with no exposed port has no URL: declaring protection on
  one fails the render.

`forge.OnHosted` is also the runtime of a managed database, bucket, key-value
store, LLM, email sender and managed identity. Each of those refuses
`protection`: none of them is a URL a visitor loads (a bucket's access is its
`public_read`; a gate in front of the identity's sign-in pages would lock
everyone out).

## What a preview records by default

In a **preview instance** (an env with `Bundle.preview`, which `forge env preview
create` binds on every render of the copy it writes; see `deploy/preview`) an
undeclared binding resolves to `forge.Protection {}`: org members and bypass
tokens. The template env itself (`deploy/kcl/preview/`) and every other env
resolve an undeclared binding to public, exactly as before the field existed.

What that gate does is the table above: do not rely on it to keep a preview
private, and expect that it may ask a visitor to sign in. For a preview anyone
must be able to open, declare `modes = []` on the binding in the template env;
every instance copies it. A changed gate counts from a new release: commit it and
run `forge env deploy <env>`.

## What the render and the shape record

The render's `protection` lists each protected binding, sorted by target, with
every default written out and where it came from:

```json
{"target": "web", "modes": ["bypass_token", "org_members"], "session_hours": 168, "source": "preview_default"}
```

`source` is `declared` or `preview_default`. A public binding has no entry, and
an env whose bindings are all public carries no key, so its shape hashes as it
did before. `forge env render` prints a note naming each recorded gate on
stderr, and `forge env render --json` includes the same list.

## It never replaces your app's sign-in

The gate is the platform's and sits in front of the app. It never reads,
consumes or replaces your app's own authentication: the request's
`Authorization` header reaches the app untouched, and managed identity keeps
signing in your app's users as before. Keep the browser and the API on one
origin (`/_api`, `deploy/hosting`) so one admission covers both.
