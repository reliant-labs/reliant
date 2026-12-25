---
name: deploy/managed-identity
description: forge.ManagedIdentity, an env's users declared in KCL — roles, the applications that sign users in, the workloads that read tokens, share_with, SMTP, seed users — administering a hosted env's users with `forge cloud identity` (verbs, the identity:read/manage scopes, password-set codes), how forge fills each consumer's typed config (jwt_issuer, oidc_client_id, ...) with no app code change, what it delivers per runtime, what is refused, sign-in (owners, signup modes, passkeys, magic links, Google/GitHub with your own OAuth client, mail addressing, the optional login_policy output), and what is not built yet (hosted login).
---

# Managed identity

`Bundle.identity = forge.ManagedIdentity {...}` declares an env's users. The control plane converges an identity-provider instance to it; forge records the **declaration** in the release shape (`shape.identity`, names only) and fills every consumer's typed config from the instance's outputs. You write no `config.k` line and no app code for it, and copy nothing between files.

```python
# deploy/kcl/identity.k, imported by every env
IDENTITY = forge.ManagedIdentity {
    roles = [
        forge.IdentityRole {key = "admin", display_name = "Administrators"}
        forge.IdentityRole {key = "member"}
    ]
}

# deploy/kcl/prod/main.k
identity = idn.IDENTITY                                   # runs on the control plane (hosted)

# deploy/kcl/dev/main.k: the same declaration on the env's host-run Zitadel
identity = idn.IDENTITY | {runtime = forge.IdentityOnHost {infra = "idp"}}

# a preview env reusing its project's staging users
identity = forge.ManagedIdentity {share_with = "staging"}
```

## What you declare

| field | meaning |
|---|---|
| `runtime` | `forge.OnHosted {}` (default; needs `control_plane`) or `forge.IdentityOnHost {infra}` (a `HostInfra` with `engine = "zitadel"`) |
| `login.mode` | `native` (default): the app's own form plus the server-side login broker. `hosted` is **phase 2**: accepted and recorded, nothing converges it yet |
| `roles` | `key`, `display_name`, `group`; `members_from = "console"` (default) or `"declared"` with `members = [emails]`, a set converged from KCL and read-only in the console |
| `applications` | derived when empty: one `native_broker` named `<env>:api` for the workload `api`, else one per service workload. `redirect_uris`, `logout_uris`, `login_uri` are literal overrides |
| `consumers` | derived when empty: every service workload on a runtime that can reach the instance. `fields = forge.IdentityFields {...}` remaps an output to a non-standard config field (an app validating two issuers); `deliver_only = True` is the general "deliver, I will read the Secret myself" escape hatch: the control plane still writes `forge-identity-<name>` (+ `-jwks`) to the workload's cluster, but forge projects nothing into the workload (no env, no volumes) and does not refuse hand-set values. Use it for a workload that reads the Secret itself, or while adopting an identity whose workload still reads legacy config; flip it off to let forge fill the typed config |
| `machine_users` | `name`, `roles`, `key_secret` + `cluster`: where its key is delivered (hosted instance); a host-run one keeps the key in the env's secret store |
| `smtp` | `host`, `port`, `user`, `sender`, `password = forge.ManagedSecret {name = ...}`: a **name**, never the password, under `RELIANT_IDENTITY_INPUT_` on a hosted identity (see Inputs below). Omitted, a hosted instance uses platform delivery (`email`), a dev one its mailpit |
| `seed_users` | only in an env that declares `lifecycle = "local"` or `"ephemeral"` |
| `domain` | your own issuer domain; needs `public = True` (or hosted login) |
| `public` | ask for a public route. **Private by default** |
| `project_name` | the identity project's name (default: `Bundle.project`); settable so an adopted instance keeps its legacy name |
| `share_with` | a bare env name **of the same project**. The owner must declare an identity and not itself be a sharer: no chains. A sharer declares only applications and consumers |
| `owners`, `owner_role` | people who must be able to get in (see Sign-in below) |
| `signup`, `signup_domains`, `signup_role` | who may create an account: `invite` (default), `open`, `domain` |
| `methods`, `passkey_rp_id` | first factors offered: `password` (default), `passkey`, `magic_link` |
| `social` | `forge.IdentityGoogle` / `forge.IdentityGitHub` with your own OAuth client |
| `email` | `forge.IdentityEmail {delivery, from_name, from_local, reply_to, sender}`: how the instance's mail is addressed; `sender` names a `forge.Email` of the env to send it as (below) |

## Several identities in one env

`Bundle.identities = [...]`, keyed by `name`: load `deploy/managed-identity/several`.

A **mobile app** (`forge.ClientApp` with `sign_in = True`) signs in through the same broker and registers nothing at the identity provider: load `deploy/managed-identity/mobile` for what a hosted identity records and refuses.

## Sign-in: owners, signup, methods, social, mail

```python
IDENTITY = forge.ManagedIdentity {
    roles = [forge.IdentityRole {key = "owner"}, forge.IdentityRole {key = "member"}]
    owners = ["founder@acme.com"]                 # seeded every pass; additive and sticky
    signup = "domain"                             # invite (default) | open | domain
    signup_domains = ["acme.com"]                 # a subdomain matches only if listed
    signup_role = "member"
    methods = ["password", "passkey", "magic_link"]
    social = [forge.IdentityGoogle {
        client_id = "1234.apps.googleusercontent.com"                       # public: a literal is fine
        client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET"} # a NAME in the env's store
    }]
    email = forge.IdentityEmail {from_name = "Acme", reply_to = "help@acme.com"}
}
```

- **Owners** are created email-verified, granted `owner_role` and invited once while they have no credential. Removing one revokes nothing, so `owner_role` (default `owner`) must be a declared role with `members_from = "console"`.
- **Leaving `methods`, `signup` and `social` at their defaults leaves the instance's login policy alone** and delivers no `login_policy`: the broker keeps its legacy behaviour (password, sign-up only in development or with `auth_self_signup`). Owners and `email` alone change neither.
- **Mail is required** for `magic_link` and for `open`/`domain` signup: `smtp`, a hosted instance whose `email.delivery` is not `"none"` (platform delivery is the default; the sending domain is assigned, so `from_local` is only the local part), or a `forge.HostInfra {engine = "mailpit"}` in dev (`IdentityOnHost.mail` names it; empty = the env's only one).
- **`email.sender`** names a `forge.Email` of the same Bundle (`Bundle.emails`), so the identity's mail goes out the way the env's app mail does, from one declaration. Where that Email is delivered decides how. On `forge.OnHosted` (a hosted instance), the platform relay sends from the Email's domain once it is a verified sending domain of your org, and from the platform's domain until then (shape `email.sender`). On `forge.EmailOnSMTP`, it becomes the identity's `smtp` (its password must be a `forge.ManagedSecret`, its username a literal, and it needs a `domain`). This legacy identity SMTP shape cannot represent TLS modes: `starttls` and `implicit` are refused rather than silently ignored. Only `tls = "none"` on loopback for a host-run identity is supported; use `forge.OnHosted` for hosted identity mail or `forge.EmailOnMailpit` locally. On `forge.EmailOnMailpit` (a host-run instance), that Mailpit catches it (`dev_mail`). The From is the identity's `from_name`/`from_local` when set, else the Email's, at the Email's domain. A sender excludes `smtp` and `delivery = "none"`. Existing `email.delivery` declarations are unchanged.
- **Inputs are named under `RELIANT_IDENTITY_INPUT_`** on a hosted identity: each social provider's `client_secret` (and `client_id` when it is a `forge.ManagedSecret`), the `smtp` password, and the password of an `email.sender` on `forge.EmailOnSMTP`. The control plane's identity reconciler reads them, and Reliant Cloud's may read an identity's inputs only under `RELIANT_IDENTITY_`; `RELIANT_IDENTITY_INPUT_` is the part reserved for them, which no output reaches. A name outside `RELIANT_IDENTITY_` would be a denied read there, so it is refused at render with the name to use (`SMTP_PASSWORD` becomes `RELIANT_IDENTITY_INPUT_SMTP_PASSWORD`); a name elsewhere under `RELIANT_IDENTITY_` still works and is warned by `forge env render` and `forge env deploy`. An identity's outputs go to `RELIANT_IDENTITY_<NAME>_*`, and the control plane deletes them all when the identity is removed, so an identity named `input` or `input-…` together with an input inside its outputs is refused. On a control plane you run (`forge.ControlPlane {endpoint = ...}`) forge does not know the secret policy, so these cases render with a warning instead. A dev identity (`IdentityOnHost`) reads the env's own store and takes any name.
- **Social client secrets never reach a pod**: the shape records the NAME, only the reconciler reads it, and a workload whose env reads it is refused. Rotation applies on the next pass. Setup: `deploy/managed-identity/social`; `pass_tokens` (dev-only): `deploy/managed-identity/upstream-tokens`.
- **`passkey_rp_id`** (needs `passkey` in `methods`) pins the WebAuthn relying party. Default: the host of the app's sign-in origin (`localhost` in dev). Passkeys are bound to it forever.
- **`user_id_format = "uuid"`** (needs a sign-in declaration: `signup`, `methods` or `social`) gives every account the broker creates (sign-up, magic link, first social sign-in), and every owner or declared member the reconciler creates, a random UUIDv4 id instead of Zitadel's numeric one. Declare it when the ids must also be stored where users are keyed by UUID (another identity provider during a migration, a `uuid` column). Existing accounts keep their id. It is the bundle feature `shape-identity-user-id-format`, and a hosted env is refused (nothing is sent) by a control plane that does not also advertise `converges-identity-user-id-format`.

| | hosted | dev (`IdentityOnHost`) |
|---|---|---|
| mail | platform relay, or BYO `smtp` | Mailpit (`engine = "mailpit"` HostInfra) |
| social callback to register | `https://<slug>.reliantidentity.com/idps/callback` (`forge cloud identity status`) | `http://localhost:<idp port>/idps/callback` (`forge env up`) |
| passkey RP id | the sign-in host | `localhost` |

These fields are recorded in the shape (`shape.identity.owners`, `signup`, `methods`, `passkey_rp_id`, `social`, `email`, `dev_mail`) as the bundle feature `shape-identity-signin`. A control plane that does not advertise it is sent the declaration without them and converges the identity as before, so nothing is enabled that nobody converged.

## Administer a hosted env's users

`forge cloud identity` (status, users, invite, set-roles, reset, lock/unlock, revoke-sessions, delete, export), the identity line of `env status`/`env deploy`, the `identity:read`/`identity:manage` scopes, password-set codes and `--return-code`, public sign-up and `forge:identity-subject` columns: load `deploy/managed-identity/admin`.

## The issuer

`https://<slug>.reliantidentity.com`. The control plane assigns the slug **once**, when the instance is first provisioned, stores it, and never recomputes it, so renaming an env or project cannot move an issuer. The rule it assigns by is `release.IdentitySlug`:

```
<project>-<env>-<hash>      label = lower-case [a-z0-9], other runs folded to "-", at most 24 characters
hash  = first N hex digits of sha256(envID), N = 6 and grown (to 12) only to resolve a collision
```

`envID` is the control plane's immutable id for the env, never its name. The control plane's unique index, not the hash, guarantees uniqueness. A slug is at most 62 characters.

## What reaches a consumer

Typed config outputs per runtime, consumer escape hatches (`fields`, `omit`, `deliver_only`) and derived control-plane Secrets: load `deploy/managed-identity/consumers`.

## What is refused

- a hosted identity with no `control_plane`; `IdentityOnHost` naming something that is not a zitadel `HostInfra`;
- `seed_users` outside a `local`/`ephemeral` env; `domain` on a private instance;
- `share_with` that is not a bare env name (so never another project), is this env, or sits beside roles/smtp/seed users/machine users/domain/project name; sharing a host-run IdP;
- duplicate roles, applications, consumers; undeclared roles on a machine or seed user; a consumer naming an undeclared application or a non-service workload;
- sign-in rules: `domain` signup without `signup_domains` (or the reverse), a wildcard or duplicate signup domain, a `signup_role` or `owner_role` that is not a console role, a duplicate method, no method and no social provider, `magic_link` or open/domain signup with no mail, an owner that is not an email (or listed twice in any case), two providers of one type, an empty client id or a literal client secret, on Reliant Cloud, a hosted identity's input (social client secret or secret client id, smtp password) named outside `RELIANT_IDENTITY_` or, under `RELIANT_IDENTITY_INPUT_`, inside an identity's own outputs, `passkey_rp_id` without `passkey`, header characters in `email`, `email.from_local` beside `smtp`, `email.sender` naming no Email of the env, beside `smtp` or `delivery = "none"`, or on a runtime the instance cannot send through, sign-in fields on a `share_with` sharer, `IdentityOnHost.mail` naming something that is not a mailpit;
- **a hand-set field the identity fills**: a workload that sets `JWT_ISSUER`, `JWT_AUDIENCE`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URI` or `IDP_BASE` (literal or secret ref) beside `Bundle.identity` is refused, naming both. An empty value is the unset default and gives way. To bring your own issuer for an env, declare no identity there.

`share_with` ownership (the owner declares an identity, is not a sharer, same org and project) is judged where both envs are visible: the control plane at admission, since one env's render cannot see another's.

## `forge.IdentityRef`

The primitive the projection is made of; write it yourself for an output the projection does not hand out: `env = {SECOND_ISSUER = forge.IdentityRef {output = "issuer"}}`. Application outputs take `application = "<name>"`.

## Dev: `forge.IdentityOnHost`

`forge env up` converges the declaration on the env's host-run Zitadel (the `HostInfra` named by `infra`) with the library the control plane runs, authenticated by the bootstrap PAT (`idp_pat_path`), in the server's default instance. It writes `.forge/identity/<name>.json` (non-secret) and the env's secret store (broker token, client secrets, `<USER>_MACHINE_KEY`), under the env var each reference resolves to. A seed user's password is the store entry its `password_secret` names (`forge secret set --env dev <NAME>`). `auth/dev-loop` has the rest.

## Not built yet

`login.mode = "hosted"` (accepted, recorded, unconverged).
