# Project app deletion: post-deploy check and rollback

This is the rollout runbook for reliant#4421. These live checks have **not** been
executed as part of the PR fix. The release operator records the release digest,
check time, project/app/org identifiers, responses and independent remote-state
evidence before calling the rollout verified.

## Post-deploy check

Use a disposable hosted app and project in a test organization, with no valuable
data and no other live project holding that app. Sign in as the project's person
owner who also has app-admin authority in that organization. Use supported,
authenticated project operations and the app's authenticated management page;
never bypass authorization, impersonate a user or edit outbox rows to force a
result. Protected environments require their normal step-up confirmation.

1. Confirm the app is hosted and has no scheduled deletion on its management
   page, independently of Reliant's project response. Record its initial state.
2. Delete the project through the Projects page (`DeleteProject`). Expect the
   project to enter its deletion grace period and `app_deletions` to report
   `SCHEDULED` with `purge_after`. Independently refresh the hosted app's
   management page: it must show scheduled deletion with the matching deadline
   (normally a seven-day grace), not immediate purge. `ALREADY_SCHEDULED` means
   another request owns the schedule: use a clean disposable app for this check.
3. Before the deadline, restore the project (`RestoreProject`). Expect
   `CANCELLED` for its owned app deletion. Independently refresh remote app state:
   no deletion deadline remains, the app still exists and its normal endpoint
   works. A project restore response alone is not proof of remote cancellation.
4. In an isolated test deployment, have its authorized operator introduce a
   controlled transient failure of this deployment's outbound deletion calls
   (for example, a scoped network fault), without affecting other tenants. Do
   not disable authorization or simulate a permanent refusal. Delete the
   disposable project again. Expect the project delete to commit and its app
   result to be `PENDING`, not lost or treated as a terminal refusal. Through
   authorized read-only database access, inspect `project_app_deletions` for
   this project: `want='deleted'`, `state='pending'`, a nonempty `request_key`,
   and retry metadata. Save the key and independently inspect remote app state;
   a lost response may mean scheduling already happened remotely.
5. Remove the fault and let the compatible worker run without repeating the
   delete request. Observe the row converge to `done` / `scheduled`, and verify
   the remote schedule and deadline independently. Retry backoff can grow to
   six hours; inspect `next_attempt_at` and worker logs rather than assuming a
   short fixed wait proves failure. A crashed attempt can wait for its lease.
6. Prove compensation too: while that schedule exists, reapply the scoped fault
   and restore the project. Expect `PENDING` and durable `want='restored'`,
   `state='pending'` using the schedule's original key. Remove the fault and let
   the worker converge without another restore request. Expect `done` /
   `cancelled`; independently verify the remote deletion deadline is gone and
   the app remains usable. Always remove the injected fault during cleanup.

A terminal refusal (`NEEDS_ADMIN`, `NEEDS_STEP_UP`, `NOT_ENABLED`) is not a
successful outage/retry check. Resolve it through supported authenticated
operations and repeat with a fresh lifecycle. Unknown remote outcomes, a lost
intent, a changed ownership key, a surviving deadline after cancellation, or
failure to converge are failed checks: stop further rollout and reconcile.
Never use immediate purge for this smoke test: it is irreversible.

## Rollback

**Reverting Reliant alone cannot cancel remote schedules.** An old worker cannot
process this outbox's pending compensation, and retained database rows do not
prevent remote purge. Finish reconciliation before reverting the compatible
worker; do not merely leave work waiting for a later release.

1. Stop admitting new project/app delete, restore and immediate-purge operations
   on all entry points, using the deployment's supported maintenance/traffic
   controls. Keep the current compatible worker and its authorized remote
   access running. If admission cannot be stopped, do not proceed with rollback.
2. With authorized read-only database access, inventory **all** outstanding work,
   including rows whose project has already been purged: pending rows of every
   `want`, owned schedules (`outcome='scheduled'`), and purge intent. Correlate
   project, org, app, request key, actor, deadline, state and last result with
   independent remote app state. Include remotely active schedules even when
   local rows are settled; the table is not a complete remote inventory.
3. Determine which deletions are still intended and which projects were restored.
   For intended deletions, verify the remote schedule belongs to the intended
   request and explicitly record acceptance of that continuing deletion and its
   deadline. For restores, use supported authenticated restore/cancel operations
   as an authorized person; retain the compatible worker until pending
   compensation completes. Resolve admin/step-up requirements normally through
   the app's management page. Do not directly mutate rows or cancel another
   request's deletion. Reconcile `ALREADY_SCHEDULED` with its owning operation.
4. Independently verify every required cancellation remotely, before its purge
   deadline, and confirm pending outbox work has drained with the intended
   outcomes. Unknown remote outcomes, unresolved compensation, or unaccounted
   schedules **block rollback**. Escalate and keep the compatible worker running;
   if a deadline is near, obtain an authorized cancellation rather than waiting
   for a future release. Already-started immediate purge cannot be undone; record
   the loss and escalate instead of claiming restore succeeded.
5. Only after the inventory and remote checks are signed off may the application
   and compatible worker be reverted. Leave the additive
   `project_app_deletions` table intact: no destructive down migration. Keep
   deletion admission closed until the chosen release's behavior and remaining
   accepted remote schedules have been reviewed. Record the before/after release
   digests, reconciliation evidence, and any deliberately continuing deletions.
