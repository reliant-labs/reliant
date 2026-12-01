# Webhooks out: run events to an org's endpoints

Reliant Engine slice 1, stream 4 ([reliant-engine.md](reliant-engine.md) §3.4).
An org registers webhook endpoints; every event of the org's runs
([run-event-log.md](run-event-log.md)) that an endpoint's filter admits is
POSTed to it, signed per the [Standard Webhooks](https://www.standardwebhooks.com)
spec, at least once, with exponential retry for 3 days. The API is
`EngineWebhookEndpointService` (`proto/reliant/engine/v1/webhook.proto`); this
document covers the internals.

| Piece | Where |
|---|---|
| Endpoint, secret, outbox, delivery and attempt rows | `db/migrations/*_webhook_endpoints.up.sql`, `internal/store/webhook_*_repo_ext.go` |
| Fan-out row written with each run event | `projectRunEventSQL` (`internal/store/run_event_log_projection.go`) |
| Management (create, list, update, delete, rotate, deliveries, redeliver) | `internal/webhookout` |
| Signing (Standard Webhooks v1, HMAC-SHA256) | `internal/webhookout/signing` |
| Relay, delivery workflow and its activities | `internal/webhookout/delivery`, registered in `internal/workersetup`, run by the worker root |
| The one outbound boundary (POST through the SSRF guard, traced) | `internal/webhookout/sender` |
| `EngineWebhookEndpointService` (Connect and REST under `/engine/v1/webhook-endpoints`) | `proto/reliant/engine/v1/webhook.proto`, `internal/handlers/engine_webhook_endpoint` |

## Fan-out: an outbox written in the event's own statement

The relay must never miss an event. Two designs were weighed:

- **A cursor per endpoint over `run_event_log`.** The log's `seq` orders one
  run, not an org: an org's events interleave across many runs, and nothing in
  the log is commit-ordered across runs. A global sequence (a `bigserial`) is
  allocated before commit, so a cursor `id > last` skips a row whose
  transaction commits after a higher id was read: the classic outbox gap. A
  per-run cursor would be safe (seq is commit-ordered per run), but finding the
  runs with new events means scanning every run's counter of every org with an
  endpoint on every poll.
- **A hook in the same transaction (chosen).** `projectRunEventSQL` gains one
  data-modifying CTE that inserts `webhook_outbox (run_id, seq, org_id,
  event_type)` from the same `ctr` row as the log insert, when the run's org
  (`workflows.org_id`, else its chat's) has an enabled endpoint whose filter
  admits the type. It is the same statement as the log row, so the outbox row
  exists exactly when the event does: a rollback leaves neither, and a dropped
  lifecycle repeat (no `ctr` row) writes neither. An org with no endpoint pays
  three index probes and writes nothing.

The relay (`delivery.Relay`, one per worker, like the workflow-event relay)
claims outbox rows with a lease and `FOR UPDATE SKIP LOCKED`, lists the org's
enabled endpoints, and for each whose filter admits the type records a
delivery (`ON CONFLICT DO NOTHING`) and starts its workflow; then it deletes
the row. A row whose relay died mid-fan-out is claimed again once its lease
passes, and fanning it out again is harmless (below).

An endpoint receives the events committed after it was created and enabled; a
disabled endpoint enqueues nothing, and the relay skips it.

## Delivery: one Temporal workflow per (endpoint, event)

The delivery id, also its workflow id, is `whd-<endpoint>-<run>-<seq>`
(`core.WebhookDeliveryID`), the idempotency pattern of
`RunEventDispatchWorkflow`. The fan-out starts it with `REJECT_DUPLICATE` and
treats "already started" as success, so a fan-out that runs twice attaches to
the delivery it already started: no event is delivered twice by the fan-out.

`DeliveryWorkflow` runs the `Attempt` activity under Temporal's retry policy:
first retry after 10s, doubling to at most 1h, no attempt cap, until a
`ScheduleToCloseTimeout` of 72h (`RetryWindow`): about 80 attempts. Each
attempt reads the delivery, the endpoint and the event afresh (so a new URL or
secret applies to the next attempt), sends one POST, records the attempt
(status code, latency, error) and the endpoint's failure streak, and returns a
retryable error for anything but a 2xx. When the window runs out, `Settle`
marks the delivery failed. Delivery is at least once: a receiver can see one
event again (a 2xx whose response was lost, a redelivery), and dedupes on
`webhook-id`.

An attempt that cannot be made at all settles the delivery as failed without
a request: the endpoint was disabled or deleted (deleting cascades the log), or
the event was purged with its chat.

### Signing and the request

- `webhook-id`: `msg_` + 32 hex of SHA-256 of the delivery id. Stable across
  every attempt and every redelivery of one delivery, and free of the `.` the
  spec forbids (a run id is not ours to constrain).
- `webhook-timestamp`: the attempt's time, unix seconds.
- `webhook-signature`: `v1,<base64 HMAC-SHA256(key, id.timestamp.body)>` for
  every active secret, space delimited. `signing_test.go` pins the spec's
  reference vectors.
- Body: the Standard Webhooks payload structure, `{"type", "timestamp",
  "data": {run_id, seq, event_version, workflow_id, payload}}`, where
  `timestamp` is when the event occurred and `payload` is the run event's
  (ids and statuses, never content or credentials). It is a pure function of
  the event, so every attempt sends the same bytes.

### Egress

Requests go through `netguard.New()`, the guard `http/request@1`'s runner
uses: the resolved address is vetted at dial time (no loopback, private,
link-local, metadata, or transition forms, so DNS rebinding cannot reach one),
no ambient proxy, and redirects are never followed (a 3xx is a failed
attempt: a redirect is how a public URL reaches a private one). Like
`http/request@1`, this does not change with `allow_private_egress`. Creating or
updating an endpoint also refuses a URL whose host resolves to such an address,
and requires https with no credentials in the URL.

## Secrets and rotation

A secret is `whsec_` + base64 of 32 random bytes, returned once by Create and
RotateSecret and otherwise never: it is stored sealed by the vault under the
org's tenant (`vault.OrgTenant`), with AAD naming the endpoint and the secret
row, so a ciphertext copied elsewhere does not open. A rotation makes the new
secret current and gives the previous one an expiry at the end of the overlap
window (default 24h, at most 7 days, 0 to retire a leaked secret at once); any
secret still in an earlier overlap expires at once, so at most two sign. Every
delivery in the overlap carries both signatures.

## Disabling an endpoint that keeps failing

Each attempt moves the endpoint's failure streak: a 2xx clears
`failing_since`, a failure sets it if unset. When a delivery exhausts its
window, `Settle` disables the endpoint if its streak started at least
`RetryWindow` ago: every attempt to it has failed for 3 days, not just this
event. Only the first caller disables it. The disable is recorded on the
activity stream (`forge/pkg/activity`: actor `system/webhooks`, verb `disable`,
target `webhook_endpoint`, scope the org, with the reason and the streak's
start). Deliveries still in flight end at their next attempt as failed;
enabling the endpoint again (Update) clears the streak, and Redeliver resends.

## Redelivery

`Redeliver` reopens a settled delivery as pending and starts its workflow
under the same id with `ALLOW_DUPLICATE`, so the same `webhook-id` goes out
and attempt numbers continue. A delivery still in flight, or to a disabled
endpoint, is refused with FailedPrecondition.

## Authorization and isolation

Every method acts for a caller in one org. The handler resolves it with
`orgs.Resolver.ActingOrg`: a key acts in its own org (another `org_id` is
PermissionDenied), a person in the named org or their default. A caller must be a live member of
the org through a credential not bound to another org, and either the org's
service account (an Engine app key) or an owner or admin acting as a person:
an endpoint receives every run's events in the org, whoever started them, so a
plain member, or an admin's CLI login, may not register one. Another org's
endpoint or delivery answers NotFound, as if absent. The service-account
predicate is `auth.IsServiceAccount` (`webhookout.AuthPrincipals`). A service
account reaches the RPCs only once they are on the engine allowlist
(`internal/grpc/interceptors/service_account_procedures.go`, owned by the
Engine API stream), and every Engine RPC is also behind the per-org Engine
switch that stream adds.

## Gaps

- No retention of the delivery log yet; it goes with its endpoint. A follow-up
  prunes settled deliveries older than Engine's retention window.
- `message.delta` is never in the run event log, so it is never delivered.
- An org may register at most 20 endpoints.
