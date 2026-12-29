# Realtime: live updates from Postgres to the browser, without browser SQL

**Status:** proposed, 2026-12-14. Needs an owner decision on section 6.
**Related:** `compare` skill (Supabase row: "realtime channels"),
control-plane `internal/proxy/deploy_serve.go` (hosted SSE and WebSocket
pass-through), `pkg/dbquery/guard.go` (`pg_notify` refused for ad-hoc
queries), managed database pooler (`managed_database.pooler_enabled`).

## Summary

A SaaS needs "the screen updates when the data changes": a list that gains a
row another user added, a job whose status moves, a presence dot. Supabase
sells this as Realtime, which streams the database's change log to the
browser and filters it by row-level security. We have decided not to query
the database from the browser (RLS from the browser is out), so we need the
same outcome with authorization staying in handler code.

**Proposal:** `pkg/realtime`, a forge library plus codegen, built from parts
forge already has:

1. **Signal: Postgres `NOTIFY`, inside the writing transaction.** A handler
   calls `realtime.Publish(ctx, tx, "orders", orderID)` in the same
   transaction as its write. Postgres delivers the notification only if the
   transaction commits, so a client never sees an event for a write that
   rolled back. The payload is a topic and a key, never row data.
2. **Fan-out: one `LISTEN` connection per replica.** Each `api` replica holds
   one dedicated session connection (never through the transaction pooler),
   and fans each notification out to that replica's own subscribers. No
   broker, no new infrastructure: every replica hears every commit.
3. **Delivery: a Connect server-streaming RPC.** The browser subscribes with
   an ordinary generated RPC (`WatchOrders`), so the stream has the same
   sign-in cookie, the same `/_api` origin, the same tracing, the same
   `auth_required` default and the same per-row scoping in handler code as
   every other call. The hosted proxy already passes long-lived streams
   through and counts them as activity.
4. **Read: the client refetches through the authorized RPC.** An event says
   "order 42 changed"; the generated hook re-runs `GetOrder(42)` (or
   invalidates the list query). Authorization is decided once, in the read
   handler, exactly as for a page load. An event about a row the caller may
   not see costs a refetch that returns NotFound, never a leak.
5. **Resume: a cursor, not a promise of delivery.** `NOTIFY` is
   fire-and-forget: a replica that reconnects has missed what happened while
   it was away. The stream carries a cursor (the server's last-seen commit
   time per topic); on reconnect the hook sends it, and the server answers
   "resync" when it cannot prove continuity. The client then refetches its
   queries. Correctness never depends on every event arriving.

## Why this and not the alternatives

| Option                                                                | For                                                                                               | Against                                                                                                                                                                                                                                                                                | Verdict                                                                                            |
| --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| **LISTEN/NOTIFY + Connect stream + refetch** (this)                   | Transactional, no new infra, auth stays in handlers, works on the managed Postgres we already run | 8000-byte payload cap (we send keys only); the notify queue serializes commits that notify, good to thousands of notifications a second, not hundreds of thousands; lost events while disconnected (handled by resync)                                                                 | **Build now.** Right size for every SaaS we expect in the next year                                |
| **Logical replication / WAL streaming** (Supabase Realtime, Debezium) | Captures every change with no app code, including writes from outside the app                     | Needs `wal_level=logical` and a replication slot per consumer; a stalled consumer makes Postgres retain WAL until the disk fills, on a database we operate for the tenant. Per-row authorization over raw changes is the hard problem Supabase solves with RLS, which we are not doing | **Later, as change data capture** for search indexes, analytics and webhooks, not for browsers     |
| **A broker** (NATS, Redis pub/sub, Valkey)                            | Scales fan-out past one database's notify queue                                                   | A second stateful system per environment, not transactional with the write (publish after commit can be lost, publish before can announce a rollback)                                                                                                                                  | **Not needed.** Revisit if a customer outgrows the notify queue; the `Publish` API does not change |
| **Sync engines** (Electric, Zero, PowerSync)                          | Local-first apps, offline, partial replication                                                    | Their own auth model and their own server; a framework decision a customer makes, not one we make for them                                                                                                                                                                             | **Compatible, not built in.** A customer can run one as a workload                                 |
| **WebSockets**                                                        | Bidirectional                                                                                     | Nothing here needs client-to-server push beyond ordinary RPCs; WebSockets bypass Connect's typing and middleware                                                                                                                                                                       | **No.** Server streaming covers it                                                                 |

## What is built

| Piece                                                                | Where                                                                                                                                                                           |
| -------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `realtime.Publish(ctx, tx, topic, key)`                              | `pkg/realtime`; refuses outside a transaction, and refuses a topic or key that would exceed the payload cap                                                                     |
| The per-replica listener and hub                                     | `pkg/realtime`; a graph component started by `server`, one dedicated connection, bounded per-subscriber buffers (a slow client is told to resync, never allowed to grow memory) |
| `stream` RPCs in proto, `option (forge.watch) = { topic: "orders" }` | codegen: the server-streaming handler skeleton (subscribe, filter by topic, forward keys), the TypeScript hook `useWatch` that invalidates the matching queries                 |
| Telemetry                                                            | one span per subscription, gauges for subscribers and dropped/resync counts per topic, a default alert on resync rate                                                           |
| Lint                                                                 | a `Publish` outside a transaction; a `stream` RPC with `auth_required: false` (refused unless declared)                                                                         |
| Dev                                                                  | works under `forge env up` with no setup; the dev proxy already passes streams                                                                                                  |

## Hosted implications

- **Pooler.** When `managed_database.pooler_enabled` turns on, the listener
  must bypass the transaction pooler (a `LISTEN` on a pooled connection is
  silently lost when the server connection is handed to another client). The
  library takes the direct URL; forge's env render passes it.
- **Sleep.** An open stream is activity, so a free env with a tab open does
  not sleep. That is correct (a user is watching) and is stated in the skill.
- **Request limits.** Streams are exempt from any future per-request timeout
  on the hosted proxy; a server heartbeat every 25 seconds keeps
  intermediaries from closing idle streams.

## 6. Owner decisions

1. Build `pkg/realtime` on LISTEN/NOTIFY now; defer CDC (recommended).
2. Name: `realtime` (recommended) or `live`.
3. Advertise it in `compare` as the answer to "realtime channels" once
   shipped, and not before.
