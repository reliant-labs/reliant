---
name: api/rate-limit
description: Rate limiting a forge API — it is already on. The scaffolded server chain runs forge/pkg/middleware's per-key token bucket (keyed by the signed-in user, else the peer IP; LRU-bounded so spoofed IPs cannot exhaust memory) at RATE_LIMIT_RPS=100 and RATE_LIMIT_BURST=200 by default; change or disable it per env through config, and find the other ready-made hardening middleware (idempotency keys, webhook signatures, security headers, redaction, audit).
keywords:
  - rate limit
  - rate limiting
  - rate limiter
  - throttling
  - throttle requests
  - too many requests
  - "429"
---

# Rate limiting

**Asked to add rate limiting to a forge API? It is already there; do not add a
limiter package or a gateway for it.** The scaffolded server chain
(`serverkit.NewChain`, wired in the generated serve command) includes
`middleware.RateLimitInterceptor` from `forge/pkg/middleware`
(`RateLimitInterceptorV2` on connect-go v2): a token bucket per key, the
authenticated subject when there is one and the peer IP otherwise. Keys live in
an LRU of 10,000, so anonymous traffic with spoofed addresses cannot grow
memory. An over-limit call fails with `resource_exhausted` (HTTP 429).

It runs after auth in the chain (trace → recovery → request-id → logging →
tracing → metrics → deadline → auth → audit → **rate-limit** → …), so the key
is the verified user.

## Tune it per env

Two typed config fields in `proto/<project>/config/v1/config.proto`, set like any other config
(`forge env config <env>` prints the resolved values):

| Field | Env var | Default | Meaning |
|---|---|---|---|
| `rate_limit_rps` | `RATE_LIMIT_RPS` | 100 | steady requests per second per key; 0 or less turns limiting off |
| `rate_limit_burst` | `RATE_LIMIT_BURST` | 200 | burst before throttling; raised to the rps when lower |

Set them on the workload's `env` in `deploy/kcl/<env>/main.k`. A project that
removed the two fields from its config proto gets no limiter.

A different key (per org, per API key) or a per-rpc limit is your own
interceptor beside it; `forge project libraries middleware` prints the
library's API.

## The rest of the hardening middleware

Same library, ready to wire: `IdempotencyInterceptor` (an `Idempotency-Key`
replays the first response), `VerifyHMACSHA256` and `WebhookEventID` for webhook
signatures and dedupe, `SecurityHeadersMiddleware` (on by default),
`Redact` for logs, and `AuditInterceptor` (`observability/audit-log`).
