---
name: deploy/protection
description: Access protection for hosted URLs — `forge.Protection` on a workload's or frontend's `forge.OnHosted` binding (team sign-in, bypass tokens, a shared password), previews gated by default, what the render and the release shape record, and the plain status today — declared and recorded, enforced only by a control plane that advertises `enforces-protection`.
---

# Access protection for hosted URLs

`forge.Protection` puts a gate in front of a hosted workload's or frontend's
platform URL: who may load it before your app sees the request. It is declared
per env, on the binding's `forge.OnHosted`:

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

## Status today: declared and recorded, not yet enforced

**No control plane enforces the gate yet.** forge validates the declaration,
resolves it, prints it on `forge env render` and records it in the release
shape (`protection`). A control plane enforces it only once it advertises the
`enforces-protection` capability; until then every hosted URL is served
public, as before. A control plane that does not decode the shape's
`protection` key (the `shape-protection` document feature) is sent the release
without it. Declare the gate now and it holds from the first deploy after the
control plane enforces it, with no change to your code.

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

## Previews are protected by default

In a **preview instance** (an env with `Bundle.preview`, which `forge env
preview create` binds on every render of the copy it writes; see
`deploy/preview`) an undeclared binding resolves to `forge.Protection {}`: org
members and bypass tokens. The template env itself (`deploy/kcl/preview/`)
and every other env resolve an undeclared binding to public, exactly as before
the field existed.

To make one preview binding public, declare `modes = []` on it in the template
env; every instance copies it.

## What the render and the shape record

The render's `protection` lists each protected binding, sorted by target, with
every default written out and where it came from:

```json
{"target": "web", "modes": ["bypass_token", "org_members"], "session_hours": 168, "source": "preview_default"}
```

`source` is `declared` or `preview_default`. A public binding has no entry, and
an env whose bindings are all public carries no key, so its shape hashes as it
did before. `forge env render` prints a note naming each gate on stderr, and
`forge env render --json` includes the same list.

## It never replaces your app's sign-in

The gate is the platform's and sits in front of the app. It never reads,
consumes or replaces your app's own authentication: the request's
`Authorization` header reaches the app untouched, and managed identity keeps
signing in your app's users as before. Keep the browser and the API on one
origin (`/_api`, `deploy/hosting`) so one admission covers both.
