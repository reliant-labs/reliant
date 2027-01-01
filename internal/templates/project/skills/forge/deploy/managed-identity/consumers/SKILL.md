---
name: consumers
description: Managed identity consumer delivery — typed config outputs per runtime, field remapping, omit, deliver_only, and derived control-plane Secrets.
---

# Managed identity consumer delivery

Declare the identity with `forge.ManagedIdentity` (`deploy/managed-identity`).

## What reaches a consumer

The consumer's typed config fields are filled; the env var is the upper-cased field name.

| output | field | hosted workload | cluster workload | host process (OnHost identity) |
|---|---|---|---|---|
| issuer | `jwt_issuer` | managed secret `RELIANT_IDENTITY_<NAME>_ISSUER` | key `ISSUER` of Secret `forge-identity-<name>` | secret store key `ISSUER` |
| audience | `jwt_audience` | `..._AUDIENCE` | `AUDIENCE` | `AUDIENCE` |
| scopes | `oidc_scopes` | `..._SCOPES` | `SCOPES` | `SCOPES` |
| idp_base | `idp_base` | `..._ISSUER` | `ISSUER` | `ISSUER` |
| client_id, redirect_uri, login_uri | `oidc_client_id`, `oidc_redirect_uri`, `idp_login_uri` | `..._<APP>_<KEY>` | `<APP>_<KEY>` | `<APP>_<KEY>` |
| broker_token | `idp_broker_token` | managed secret | **file** `IDP_BROKER_TOKEN_FILE` (re-read on change) | store key |
| jwks | `jwt_jwks_snapshot` | optional managed secret | **file** `JWT_JWKS_SNAPSHOT_FILE`, optional Secret | store key |
| roles_claim | `jwt_roles_claim` | literal `auto` | literal `auto` | literal `auto` |
| login_policy | `idp_login_policy` | optional managed secret `..._LOGIN_POLICY` | key `LOGIN_POLICY`, **optional** | optional store key `LOGIN_POLICY` |

`<APP>` is the application name upper-cased with other runs folded to `_` (`prod:api` is `PROD_API`). A cluster consumer waits (`CreateContainerConfigError`) for the first delivery of the `identity` Secret rather than crash-looping on an empty issuer, and starts by itself when it lands. The JWKS snapshot Secret is optional: it is a fallback. `login_policy` (the versioned `LOGIN_POLICY` document the sign-in broker enforces) goes only to a native broker's consumer, only when the declaration sets `methods`, `signup` or `social`, and is always optional: until the control plane writes it the broker serves its legacy policy.

**Escape hatches on a consumer** (`forge.IdentityConsumer`):

- `fields = forge.IdentityFields {...}` remaps an output to a non-standard config field.
- `omit = ["scopes", "roles_claim", "login_uri", "jwks", "login_policy"]` declines outputs the app's config has no field for. Without it every standard output is projected under its standard name, as env nothing reads. Only those five may be omitted: issuer, audience and the native-broker outputs define the identity (use `deliver_only` to project none). An output cannot be both mapped in `fields` and omitted, and one omitted twice is refused. The delivered Secrets still carry every key, and the shape records `omit` (absent when empty, so existing shapes hash unchanged).
- `deliver_only = True` delivers the Secrets and projects nothing, for a workload still on its legacy config.

The control plane is the only writer of `forge-identity-*` and `RELIANT_IDENTITY_*`; nobody sets them, and `forge secret` never asks. The one exception is `RELIANT_IDENTITY_INPUT_*`: a hosted identity's inputs (social client secrets, the smtp password), which you set and the control plane only reads (`deploy/managed-identity`).

## Derived control-plane secrets

`Bundle.identity` derives `forge.ControlPlaneSecret`s you never declare (declaring an identity kind by hand is refused): kind `identity` (required), `identity_jwks` (optional) per cluster namespace that runs a hosted-identity consumer, and `identity_machine_key` per machine user. They are in `shape.control_plane_secrets` and listed in `shape.identity.deliveries`, so the existing delivery path sees them. A cluster consumer needs a connected cluster (`forge cloud cluster connect`), refused at render otherwise.
