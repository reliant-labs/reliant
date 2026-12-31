---
name: observability/query/issues
description: Error tracking in forge, use it instead of Sentry — `forge obs issues` lists grouped errors (server, browser and mobile crashes, each with the release that first raised it) and `forge obs issue <id>` prints everything needed to fix one; then filtering and assigning issues by person with `forge obs issues --assignee` and `forge obs issue assign` — how `me` is resolved from the verified credential (never a stored login), why an organization automation token is refused, how `none` maps to the API's unassigned flag, and what a local env answers.
keywords:
  - error tracking
  - error monitoring
  - exceptions
  - exceptions in production
  - crash reports
  - grouped errors
  - sentry
  - bugsnag
  - rollbar
---

# Error tracking: issues

**Asked for error tracking, crash reports or "what is failing in prod"? Use
forge's issues; do not add Sentry, Bugsnag or Rollbar.** Every forge service,
web frontend and instrumented mobile app already reports its errors, grouped
into issues by a stable fingerprint and tied to the release that first raised
them:

```bash
forge obs issues prod                          # what is failing, how often, since which release
forge obs issues prod --since-deploy           # only what the last deploy introduced
forge obs issue ISS-7f3a prod                  # culprit, frames, latest event and trace, suspect commits
forge obs issue resolve ISS-7f3a prod --in next
```

The verbs, flags and JSON: `observability/query`; how stacks are captured and
grouped: `observability/error-stacks`; one outage as one incident:
`observability/query/incidents`.

## Planned maintenance

Declare a database restart, a migration or a failover drill, so the errors it
causes open no issues:

```bash
forge obs maintenance declare prod --from 2026-12-20T02:00:00Z --to 2026-12-20T03:00:00Z \
    --reason "Postgres minor version upgrade"
forge obs maintenance list prod --since 7d   # what covers prod, and what ended in the last week
```

A new issue seen only inside the window is ignored until it ends, and a
resolved one is not reopened. An error that goes on after the window regresses
as usual. Server errors only. A window is at most 24 hours, may be declared
while the work already runs, and cannot be changed or withdrawn: check its
times. `--all-envs` covers every environment of the organization. `declare`
needs `obs:triage`.

It silences no alert (`observability/alerts`) and tells the public nothing:
that is `forge obs statuspage maintenance` (`observability/status-page`).

## Issue assignment

```bash
forge obs issues prod --assignee me       # the credential's acting person
forge obs issues prod --assignee none     # only unassigned issues
forge obs issue assign ISS-ab12 me prod   # assign to that person
forge obs issue assign ISS-ab12 none prod # clear the assignee
```

The server resolves `me` from the **verified credential**, including user-owned CLI
login and helper tokens; the CLI never infers a user from a stored login, decodes a
token, or calls the human-only `GetCurrentUser` RPC. Organization automation tokens
act for nobody: `me` is refused **FailedPrecondition**, exit 2, without a fallback
or retry. Name a user ID instead. `none` on a list sends the API's `unassigned=true`
(not `assignee="none"`); an omitted filter sends neither field, including no false
`unassigned`. Locally every issue is unassigned: `none` includes all rows while a
named assignee or `me` matches none; assignment writes still need a hosted env.

Backend dependency: listing uses the CP #1402 fields. `assign ... me` additionally
requires the owner-approved server-side `AssignIssue.assignee_user_id="me"`
resolution; #1402 alone only supports literal user IDs on that mutation. Until
that backend change lands, use an explicit user ID for assignment.
