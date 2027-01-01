---
name: observability/query/releases
description: Find which release was live at a timestamp or trace, inspect promotions and rollbacks, read release health without expensive polling, and follow live-release fields from issues, traces and database queries.
---

# What was live when: `forge env releases`

```bash
forge env releases list prod --since 7d      # promotions, rollbacks, failed deploys: version, when, who, commits, gates, health
forge env releases show prod v1.4.2          # commits and PRs, the shape diff vs the previous release, migrations, gates, health
forge env releases show prod prom-7f3a     # the same, by promotion id
forge env releases at prod 2026-10-21T14:05:00Z   # the release live then, and the ones bracketing it
forge env releases at prod 0af7651916cd43dd8448eb211c80319c   # …at that trace's start (control-plane envs)
forge env releases at prod 2h                # …two hours ago (or `now`)
```

`list` and `show` take `--json`, `--fields` and `--limit` like the `forge obs` verbs. `list` reads health for the newest 5 promotions by default: each verdict costs many telemetry queries on the hourly limit your alert rules share, so use `--health=false` for inexpensive polling. Each promotion's `health_lookup` is `read`, `not_read` or `failed`; no verdict is not a healthy one. The verdict needs `obs:read`; without it the release is listed with no verdict and a warning, never refused.

`forge obs issue`, `forge obs trace` and `forge db query` documents carry the live `release` (`version`, `promotion_id`, `promoted_at`, `unsettled`), so an agent can go from an error to the change that shipped it. An unreadable ledger leaves `release` out with a warning on stderr; it never fails the verb.
