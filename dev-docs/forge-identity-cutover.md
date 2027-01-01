# Forge identity cutover: readiness checklist

This checklist records evidence, not permission to deploy, export accounts, or
collect credentials. Use a disposable non-production environment and synthetic
accounts for rehearsals. Keep production sign-in on Supabase until the owner
approves the switch against the evidence below. The operator identity (tenant
zero) is not a substitute test target for Reliant's end-user identity.

## What the existing proofs cover

| Evidence on main | What it proves | What it does not prove |
| --- | --- | --- |
| [Reliant broker smoke](../.reliant/tools/signin-e2e.sh) | Local registration, server-side cookie session, one authenticated RPC, the approval gate, and logout. Run it only against the worktree's own host-only dev stack, with no production URL. | Hosted routing, social sign-in, or imported accounts. |
| [Forge's Zitadel social test](https://github.com/reliant-labs/forge/blob/main/internal/cli/social_signin_e2e_test.go) and `reliant forge cloud identity status --check-social` | Sign-in starts for Google and GitHub, and the authorize URL names the expected callback. The test also exercises refusal paths. | Completing consent at either provider, the successful return to the broker, or access to GitHub repos after sign-in. |
| [Forge's synthetic import test](https://github.com/reliant-labs/forge/blob/main/internal/cli/identity_import_e2e_test.go) | Zitadel preserves the subject, accepts the original bcrypt password, preserves verified email and the GitHub link, writes nothing on dry run, and re-imports unchanged rows without rewriting them. | An end-to-end Supabase-to-Reliant import or a successful upstream sign-in on an imported account. |

The broker, control-plane session resolver client, hosted import API and
flagged web and desktop clients have landed. This is not a release verdict:
[`AUTH_PROVIDER`](../proto/reliant/config/v1/web_config.proto) defaults to
`supabase`, the [Reliant identity declaration](../deploy/kcl/identity.k) is wired
for dev, and [control-plane prod](https://github.com/reliant-labs/control-plane/blob/main/deploy/kcl/prod/main.k)
currently binds the operator identity, not the separate Reliant end-user one.
The [hosted import gate](https://github.com/reliant-labs/control-plane/blob/main/internal/deploy/identity_tenant_zero_render_test.go)
is still off in prod.

## Run the local password-import rehearsal

From a **disposable Reliant worktree**, start its dev API and host-run Zitadel
(no control plane, frontend, seed, cluster deploy, or hosted telemetry):

```sh
scripts/forge.sh env up dev --watch --no-deploy --no-seed --no-install \
  --telemetry=local --target reliant-migrate --target reliant-api-server \
  -D host_runner=go-run
```

Once it is ready, in a second shell in that worktree, run the following with
Python 3, the `bcrypt` package, and a Forge CLI whose
`cloud identity import --help` lists `--expect-host-issuer`. If the project's
pin does not include it yet, use `FORGE_BIN` with a local build containing
[the importer fix](https://github.com/reliant-labs/forge/pull/3141); do not run
an unguarded import.

```sh
python3 .reliant/tools/identity-import-rehearsal.py
```

The script accepts no input file, environment, or URL. It generates a new
synthetic UUID, `.test` address, password, and bcrypt hash on each run. It maps
that synthetic source row to Forge JSONL in a private temporary directory and
uses the existing Forge importer on dev's host IdP. It checks that a dry run
predicts creation but sign-in still fails, that apply creates one account, and
that reapplying the same row reports it unchanged. Finally, it checks the
original password signs in, `/auth/session` returns the original UUID, and the
cookie authenticates `ChatService/ListChats`. It logs out and deletes the
fixture; the synthetic account remains only in this disposable worktree's dev
IdP. Stop your stack with Ctrl-C and discard the worktree when done.

This covers the local password slice of R5, not a live source export, hosted
control-plane import, existing product data, or either provider round trip.
Keep those checklist items open.

## Evidence required before switching sign-in

Record the tested release identifiers, environment, date, and pass/fail for
each item in the authorized rollout record. Record aggregate counts and failure
categories only; do not attach passwords, hashes, session cookies, tokens,
OAuth traces, account identifiers, or export rows.

- [ ] **R4 — Separate end-user identity.** Verify the approved declaration
  and control-plane binding: open signup, password, magic link, passkey for
  `reliantlabs.io`, platform mail, and Google and GitHub. Confirm that issuer,
  audience, JWKS and broker delivery belong to the end-user instance; the
  operator API must still refuse those users. Verify the public social callback
  and the mail delivery path independently.
- [ ] **R4 — Two live provider round trips.** With an authorized non-production
  OAuth app and a synthetic account for each provider, complete consent at
  **Google** and **GitHub**, return through the real provider callback and
  broker, and verify that the resulting server-side session can call a
  protected RPC. For GitHub, also verify that sign-in yields working repo access
  for a test repository without a second sign-in. Follow the [live provider
  rehearsal](forge-identity-social-rehearsal.md) for target approval, callback
  setup, subject verification and the current repo-access blocker. The
  authorize-URL check is a prerequisite, not a substitute for either round trip.
- [ ] **R5 — Account import, not just an importer.** First rehearse dry run,
  apply, and an idempotent re-run using synthetic source-format rows on the
  intended non-production path. Prove the same subject and existing Reliant
  account/data after sign-in, original password, verified email, and both social
  links resolving to that subject rather than a duplicate account. Before a
  production switch, authorized operators must reconcile source and target
  counts, classify import errors and link conflicts, and prove the final delta
  catches changes since the initial import. Leave the gate open if rows or
  sign-in samples are unexplained. No live export or import is part of this
  checklist's rehearsal.
- [ ] **R3/R6/R7 — Product routes and supported clients.** In Forge mode, prove
  both browser hosts can sign in through the named same-origin routes
  (`/_api/@reliant` and `/_api/@cp`). Exercise onboarding with an existing
  control-plane account, CLI and device approval, and workspace proxy sessions.
  Verify that a live server-side cookie session can decide approvals but a
  bearer or an `rlat_` token cannot; keep the self-host shared-key path. Prove
  system-browser handoff, sign-out, and daemon startup on supported packaged
  desktop platforms. Confirm existing CLI, SDK and daemon `rlat_` credentials
  still reach the endpoints they did before the switch.
- In a packaged desktop build with forge sign-in, against a control plane that
  accepts `app://bundle`: sign in; make one call to reliant-api and one to the
  control plane from the app (open a chat, open the organization settings); save
  a generated video with its Download link; sign out. Then, from a browser tab
  in the app, `fetch("app://bundle/_api/@reliant/x")` and the same with `@cp`
  answer 403, both on a web page and with `app://bundle/` open in the tab.
- [ ] **R8 — Approved change and rollback.** Record the final delta result,
  the expected one-time re-sign-in (no silent token exchange), and the plan for
  guests, which the managed app does not migrate as guest sessions. Prove
  rollback preserves accounts created during the transition. Flipping
  `AUTH_PROVIDER` back is not safe if any new account exists only in Zitadel.
  Keep Supabase available until the approved rollback window closes; record the
  sign-in funnel, auth error rate, and release-health verdict before closing it.

## Rehearsal record: hosted `auth-canary`, 2026-12-15 to 2026-12-22

Owner-approved disposable env on Reliant Cloud, since deleted:
reliant-api-server with NATS and an in-memory Temporal as sidecars, the web app
in Forge mode on the same origin, its own managed database, and a hosted managed
identity. Synthetic accounts only (`.test` addresses), nonprod Supabase
(`umoxnokojetwkrmttfqj`) as the rollback side, no production data. Forge pin
`c55830764575`; releases `canary-20261215f` through `canary-20261215j`. The env
was deleted on 2026-12-17, re-created on 2026-12-22 for step 2 (release
`canary-20261222b`), and deleted with its database the same day. Its Zitadel
instance is withdrawn then and removed after the reconciler's grace period (30
days by default). Its declaration and rehearsal script never reached main: they
are on the branch `auth-canary-step2` (commit `6a6de07a30`).

| Step | Result | Evidence (aggregate) |
| --- | --- | --- |
| 1. Sign-up, cookie session, protected RPC, logout | PASS | Broker registration created one identity user. The `Secure` server-side session (`fs_`) authenticated `ListChats` and passed the approval gate; after logout the cookie was refused. |
| 2. Google and GitHub sign-in | NOT REHEARSED | On 2026-12-22, with control-plane#5106 live in production (v1.70.0), the env was re-created with both providers declared. With placeholder client credentials both reported `applied`, and `--check-social` through the app returned each provider's authorize URL with the issuer callback as `redirect_uri`. The owner then decided to skip the rest: no OAuth clients were created, and no consent, callback, social session or imported-account link was exercised. The first complete hosted social sign-in will be at the cutover. |
| 3. Import (dry run, apply, re-apply, original password) | PASS | After control-plane#5146 reached production (v1.59.0-rc.7 enables imports for every org; the shared Zitadel accepts imported bcrypt hashes of cost 10 to 16), one synthetic source row was imported. The dry run predicted one creation and sign-in still failed. Apply created one account, and re-applying left it unchanged. The original password signed in, the session subject was the imported id, and the cookie authenticated `ListChats`. Social links on imported rows were not covered, because step 2 was not rehearsed. |
| 4. Session refresh past the access-token lifetime | PASS | One synthetic cookie session that survived restarts stayed signed in for 39 of 39 hourly probes and a final check, reaching 39h40m with no re-sign-in: more than three times Zitadel's 12h access-token lifetime. Two earlier, shorter holds were cut short by the test harness and a restart of the machine running the test, not by the session. Electron refresh and exact-App refresh were not in scope. |
| 5. MCP issuer swap | PARTIAL | Protected-resource metadata advertised Supabase plus the identity, then the identity alone. The hosted identity is private (no public issuer host), so no MCP client could complete consent against it. With the identity-only list, a Supabase bearer still authenticated `/mcp` (403 connector selection, not 401): the list scopes discovery, not acceptance. |
| 6. Rollback to Supabase | PASS | Deploying the pre-cut release with `AUTH_PROVIDER=supabase` served it in `config.js` after 221s; a nonprod Supabase session authenticated at 222s (target under 5 minutes). Deploy finished at 388s. Identity accounts and broker cookie sessions survived. |

Findings to carry into R4/R8/R9: production identity v2 and import switches
gate steps 2 and 3. Until control-plane#5779 is fixed, hosted social client
secrets must be named `RELIANT_IDENTITY_*`: under any other name the whole
identity fails to converge, password sign-in included. The public DNS record the
social callback needs (`*.reliantidentity.com`) was added on 2026-12-22 after the
canary was deleted: from outside the VPC, `/idps/callback` reaches Zitadel and
`/oauth/v2/token` is a 404. A hosted identity must be `public` for an external
MCP client.
Hosted sibling workloads cannot reach each other (Forge report fd7dbb42), so
in-pod sidecars are required. Accounts created during the forge window exist only
in Zitadel: after a rollback the web shows Supabase sign-in, and those people
cannot sign in there (R8).

## When Supabase can be retired for the managed app

Switching sign-in is not the same as removing Supabase validation. Confirm that
both web hosts are fully on Forge mode and the minimum supported desktop release
can sign in to Forge. Prove existing MCP clients can reconnect through the
control-plane OAuth issuer for **both** the workspace and Forge connectors
(R9), with no Supabase fallback traffic still required. Use the issuer-labelled
[`reliant_auth_credentials_total`](../internal/auth/authmetrics/authmetrics.go)
series (`source="supabase"`) to show approximately zero Supabase traffic over
14 days; absent or stale telemetry does not count as zero. It is an OTel counter
exported with the rest of reliant-api's telemetry, so
`reliant forge obs metrics describe prod reliant_auth_credentials_total` answers
once a release carrying it serves traffic. Only then seek the
owner's sign-off to retire the managed Supabase path (R10). This checklist does
not retire or change self-host auth.
