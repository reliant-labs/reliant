# Platform gaps, December 2026: what each limit needs and when

**Status:** proposed, 2026-12-14; owner decisions taken inline.
**Related:** `limits` in `internal/benefits/benefits.yaml` (the "Where it does
not fit" list `compare` renders), `docs/proposals/realtime.md`,
`docs/proposals/nextjs-server-rendering.md`,
`docs/proposals/existing-apps-first.md`, `docs/proposals/status-page.md`.

The `compare` skill lists seven limits. This is each one's state and the
durable fix, so each can be closed deliberately instead of worked around.

| Limit                                  | State on 2026-12-14                                                                                                                                                                                                            | Fix                                                                                                                                                                                                                                                                                                 | When                                                                  |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------- |
| **Hosted cron**                        | **Closed.** On in prod (`deploy_pipeline.hosted_cron_enabled`, control-plane #4207, forge #3173); the run meter bills runs per second. Stale "not available" text corrected in forge's `compare` skill and in seven docs pages | none                                                                                                                                                                                                                                                                                                | done                                                                  |
| **Generated backends are Go**          | By design for codegen; the limit is how it was told                                                                                                                                                                            | `existing-apps-first.md`: migration tool presets (done), declared egress, `forge db import`, "Forge without Go"                                                                                                                                                                                     | now                                                                   |
| **Key-value stores are not backed up** | The managed store is on in prod **for the Reliant org only** (owner-approved 2026-12-15: `managed_key_value_store.enabled` with `org_allowlist`, `all_orgs = False`), so no customer is exposed                                | Backups are a launch requirement: AOF plus a periodic RDB snapshot to the env's backup bucket under the database backup custody rules, with a restore declaration like Postgres's. The switch-on checklist (`docs/runbooks/managed-key-value-store.md`) gains "backups proven by a restore drill"   | before the store launches                                             |
| **No sign-in gate on deployments**     | Hosted URLs and previews are public                                                                                                                                                                                            | **Deployment protection**: `forge.Protection {audience = "org"}` on an env (default on for previews), enforced at the edge: a visitor signs in with Reliant identity and must be a member of the org; machine access with a scoped token. Never on prod by default. The app's own auth is unchanged | after egress; needed before the first team with confidential previews |
| **Hosted profiling is opt-in**         | Deliberate: profiles count against the customer's telemetry allowance                                                                                                                                                          | Keep opt-in on hosted, but make it one command (`forge obs profiling on <env>`) and turn it on automatically for 15 minutes when a latency alert fires, so the evidence exists when it is needed without a standing cost                                                                            | small, next                                                           |
| **No hosted operators**                | Shared nodes give no Kubernetes API                                                                                                                                                                                            | A per-tenant virtual cluster (the design `profile.go` already names) is the only safe way. Large, and no customer has asked. Keep "bind it to your own cluster"                                                                                                                                     | on request                                                            |
| **Free env sleep**                     | Rolling out behind a switch                                                                                                                                                                                                    | None beyond the rollout                                                                                                                                                                                                                                                                             | in progress                                                           |

## Trust: SLA, regions, backups, status history

Published in the docs as `hosting/reliability` (reliant repo):

- **Availability target 99.9% monthly**, measured by the outside-in probes,
  not a contract. Credits offered on an agreement. _Decided (owner):
  99.9%, credits by agreement._
- **Region:** Google Cloud `us-central1` for everything; database instances
  spread across zones a and b; backups in a regional bucket.
- **Other regions and clouds on request** (EU, other US regions, AWS, Azure,
  Google Cloud elsewhere), "typically two weeks from request". The
  architecture already supports it: an env binds workloads to a target, and
  the control plane deploys to connected clusters. Work per new location:
  a tenant cluster, a backup bucket in-region, a static origin in-region, the
  prober in-region. _Decided (owner): two weeks._
- **Backups:** 7-day PITR, 14 days after deletion, 7-day soft delete, none for
  claimable. Per-database retention (1 to 35 days,
  `backup.retentionDays`) is on in prod for the Reliant org only
  (owner-approved 2026-12-15, `managed_database.org_allowlist`); every other
  org's declaration is refused, never dropped. Opening it to all orgs
  (`all_orgs`) closes the most common ask.
- **Status history:** since 2026-11-25. Second-region probing and an
  independent page host stay out of v1 (status-page proposal, decision 3);
  the page says so.

## Status page: dogfood the product, not a twin of it

`forge.StatusPage` and `pkg/statuspage` exist (v1.12.0). Reliant's own
status.reliantlabs.io does not use them: control-plane keeps its own
component map (`internal/statuspage/components.go`), its own document
(`summary.json`, a different schema) and a separate site repo that renders it.
Customers cannot publish a page at all (slices 2 to 4 of the status-page
proposal are not built).

The durable fix is to build the customer path and make Reliant its first
customer, which is the proposal's own dogfood plan:

1. **Declare Reliant's page** as `forge.StatusPage` in control-plane's
   `deploy/kcl/prod/main.k`, over the `status-*` checks it already has. The
   release shape then carries the components, and the hard-coded map goes.
2. **Serve `forge.status/v1`** from the existing endpoint, built with
   `pkg/statuspage` from the declaration, beside `summary.json` until the
   site moves. The site renders with `statuspage.Render`.
3. **Slices 2 to 4 for every tenant** (history rollup, private console view,
   publish to static hosting with a custom domain), built on the same
   builder. Reliant's page then becomes an ordinary published page of
   tenant zero's prod env, and `internal/statuspage`'s bespoke endpoint is
   deleted.

Steps 1 and 2 are done on control-plane branch `feat/statuspage-dogfood`
(not yet merged). Prod declares the page, and the hard-coded catalog is gone.
platform-api serves `/status/v1/{status.json,index.html,feed.atom}` through
`statuspage.Render`, and component ids keep the history recorded since
2026-11-25. Still to do: the `reliant-labs/status` site moving to those files,
and step 3.
