---
name: operator-tokens
description: Operator tokens for admin actions (forge/pkg/adminaction) — the single-use ES256 token the control plane mints to run ONE admin rpc with ONE request body against ONE env, what it binds (procedure, sha256 of the raw body, env audience, pod, release, dry run, jti, at most 60s), the Verifier against a delivered JWKS snapshot that never fails boot, NewGuard and NewInterceptor for the admin chain, middleware.GetOperator vs GetUser, impersonation needing both opt-ins, IsDryRun and response redaction, and how the generated admin listener and the public listener use them. No control plane mints tokens yet.
---

# Operator tokens (admin actions)

An **operator** is someone operating a deployment — a person in the Forge console, a CLI user, a workflow — not a user of the app. When the control plane lets an operator run an admin action (an rpc an app offers to operators), it mints an **operator token**: a JWS signed with that env's key, valid for **one procedure, one request body, one env, at most 60 seconds, once**. The app verifies it with `forge/pkg/adminaction` and runs the handler. The token is designed so that nothing the control plane decided needs trusting on the wire: it is either bound into the token or re-checked by the app.

## What is wired today

`forge/pkg/adminaction` is the token, minting, verification, the guard and
interceptors below, and `middleware.GetOperator`. An app that declares an
admin action (`forge skill load api-admin`) runs them on its **internal admin
listener** (`serverkit.NewAdminListener`, scaffolded as
`internal/app/admin_listener.go`), bound only in an env that enables admin
actions (`forge skill load deploy/admin-actions`). Every other listener
**refuses an operator token outright** (`operator_token_on_public_listener`),
whatever its own validator would make of it.

Not shipped: the control plane that mints tokens and delivers each env's
keys. Until it is, no operator token exists to present, and the admin
listener answers `Unavailable` (`admin_keys_stale`).

## The token

`alg: ES256`, header `typ: forge-operator+jwt` (a verifier refuses every other `typ`, so a user's ID token can never pass for one), `kid: <env_id>.<generation>.<version>`. `adminaction.Claims`:

| claim | bound to | app checks |
|---|---|---|
| `iss`, `aud` | the control plane's issuer, `forge-admin:<env_id>` (`adminaction.AudienceFor`) | equal, `aud` a single string |
| `sub`, `act` | the operator; with impersonation `sub` is the app user and `act.sub` the operator (RFC 8693) | impersonation allowed by the rpc AND the env |
| `proc` | `/pkg.Service/Method` | equals the request path |
| `req` | `adminaction.BodyHash(body)`: base64url sha256 of the **exact** HTTP body | equals the hash of the bytes received; a reordered field or added space fails |
| `rel`, `inst` | release, target pod | equal to the app's release and pod name when both are set |
| `dry` | a dry run | must agree with the `Forge-Admin-Dry-Run: 1` header |
| `rsn`, `apr`, `idk` | reason (≤512 chars), approval id, idempotency key | handed to the handler |
| `jti`, `iat`, `nbf`, `exp` | 128 random bits; `exp − iat ≤ 60s` | single use (`adminaction.JTIStore`); 30s clock skew |

`adminaction.Mint` takes an `adminaction.Signer` (`KeyID`, and `Sign` returning an ASN.1 DER ECDSA signature), so the key can stay in OpenBao transit or a KMS; `adminaction.NewKeySigner` wraps an in-process P-256 key. Mint refuses a token with no procedure, no body hash or a lifetime over 60s, so no wildcard or long-lived token can exist. `adminaction.KeySet` builds the JWKS snapshot document apps verify against.

## Verifying in an app

```go
v, err := adminaction.NewVerifier(adminaction.VerifierConfig{
	Keys:     auth.JWKSSnapshot{File: "/etc/forge-admin/jwks.json"}, // delivered by the control plane
	Issuer:   cpIssuer,
	Audience: adminaction.AudienceFor(envID),
	Release:  os.Getenv("FORGE_RELEASE"),
	Instance: os.Getenv("HOSTNAME"),
})
guarded, err := adminaction.NewGuard(adminaction.GuardConfig{Verifier: v, Actions: actions}, adminMux)
ic, err := adminaction.NewInterceptor(adminaction.InterceptorConfig{Actions: actions, Impersonation: envAllowsImpersonation})
```

- **Keys never fail boot.** The verifier reads only the delivered snapshot (`auth.SnapshotKeys`): absent keys, or keys older than 7 days, make every call fail `Unavailable` (`admin_keys_stale`) while the app, and its public listener, run normally. A control plane that stops re-delivering disables admin access on its own.
- **`NewGuard`** runs before Connect decodes: a path not in the admin table is 404; anything but an uncompressed `application/json` POST within the size limit is `InvalidArgument`; then the bearer token is verified against the path and the body's hash, and the operator is put on the context.
- **`NewInterceptor`** (connect-go v2; `NewInterceptorV1` for v1) is the admin chain's auth slot: it refuses a call that did not come through the guard or that also carries a user credential, re-checks the procedure against the table, enforces each procedure's `adminaction.Policy` (impersonation, dry run, roles) and clears `debug_redact` fields (plus any `Redact` marks, such as the fields the admin manifest marks `x-forge-redact`) from responses, on a copy.
- `actions` is an `adminaction.Table`: `adminaction.Procedures` (procedure → `Policy`) or `adminaction.ProcedureSet` (the generated admin-procedure set, a `map[string]struct{}`, every entry with the strictest policy). `adminaction.ServiceProcedures` reads one from a service's descriptor, with each rpc's `impersonate` and `dry_run`; the admin listener builds its table that way.
- You rarely wire these by hand: `serverkit.NewAdminListener` builds the verifier from `serverkit.AdminConfigFromEnv()` (`FORGE_ADMIN_ADDR`, `FORGE_ADMIN_JWKS[_FILE]`, `FORGE_ADMIN_ISSUER[_FILE]`, `FORGE_ADMIN_AUDIENCE[_FILE]`, `FORGE_ADMIN_IMPERSONATION`, `FORGE_ADMIN_ACTIONS_DISABLED`, `FORGE_RELEASE`, `HOSTNAME`), which forge's render sets.

Every refusal carries a stable reason in `x-forge-error-reason` (`jti_reused`, `inst_mismatch`, `proc_mismatch`, `req_hash_mismatch`, `release_skew`, `impersonation_not_allowed`, …; the `Refusal*` constants), and the handler never runs.

## In a handler

```go
op, err := middleware.GetOperator(ctx) // who is operating; Unauthenticated on any non-admin call
if adminaction.IsDryRun(ctx) { /* report what would change, change nothing */ }
```

- **`middleware.GetUser` returns no user on an operator call**, so row-scoping code never mistakes an operator for a customer.
- **Impersonation** ("run as user X") needs both the rpc's opt-in and the env's (`InterceptorConfig.Impersonation`). Then `GetUser` returns the user's claims with `Claims.ImpersonatedBy` naming the operator, so row scoping keeps working and the actor stays visible. Fill the user's roles and org with `InterceptorConfig.ImpersonatedUser`.
- Projects created before `GetOperator` was scaffolded can call `authn.GetOperator` from `forge/pkg/authn` directly.
