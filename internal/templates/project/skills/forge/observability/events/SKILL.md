---
name: observability/events
description: The org's platform event log from the shell — `forge events list|tail|show` reads the typed events the control plane records when something changes (a release cut or promoted, a health verdict, a gate, an alert, an issue, a test run, a scan), the events Reliant automations trigger on. Which types exist, the scope each family needs, the filters, and how an agent waits for one event.
---

# Platform events: `forge events`

The control plane records one typed event per state change, in the
transaction that makes the change: a change that rolls back records nothing.
They are the org's, numbered in commit order and kept 30 days. Reliant
automations follow this log (`integration: reliant_cloud, events: [...]`);
`forge events` is the same read for a person or an agent. How automations
trigger on them: https://docs.reliantlabs.io/automations/platform-events.

```bash
forge events list                                   # this project's last 24h
forge events list --type release.* --env prod --since 7d
forge events list --type issue.new,issue.regressed --workload api --json
forge events tail --type alert.* --env prod         # follow, one line per event
forge events show <id>                              # envelope + typed payload
```

## Reading

| Verb | What it does |
|---|---|
| `list` | `--since` a time (`24h` default, `7d`, RFC 3339, a date): the newest `--limit` (100) events recorded since then, oldest first. `--since <cursor>`: the first `--limit` after it, and the command to read on |
| `tail` | Follows from now (or `--since`), printing each event as it lands. Polls sooner while events land, backing off to 30s while quiet; waits out an unreachable control plane. `--count N` stops after N |
| `show <id>` | One event: project, env, workload, release, actor, subject, and the payload as JSON |

Filters (all verbs but `show`; AND across flags, OR within one, repeatable or
comma-separated): `--type` (exact `release.promoted` or a family
`release.*`), `--env` (name or id), `--workload`, `--project` (default: this
checkout's forge.yaml name; `--all-projects` for the org). Events an env's
declaration keeps from automations are shown, marked `[not for automations]`;
`--eligible-only` shows what an automation would see.

`--json`: `list` prints one document (`events`, `next_cursor`, `has_more`,
`head_cursor`, `omitted`, with `ok`/`exit_code`); `tail --json` prints one
event per line. Each event is the control plane's `PlatformEvent` in proto3
JSON as sent (lowerCamelCase), so a field this forge does not know still
arrives. The payload is the one key named after the type:
`release.health_verdict` → `releaseHealthVerdict`.

**Waiting for an outcome** (an agent after a deploy):

```bash
forge events tail --type release.health_verdict --env prod --count 1 --json
```

blocks until the next verdict in prod and prints it. Prefer `forge obs check
<env> --wait` for the release you just shipped; this is for "whatever lands
next".

Exit codes: 0 read (also when nothing matched, and an interrupted tail), 1 a
flag or cursor is wrong (or `show` found no event you may read), 2 the events
could not be read: no credential, refused, or a control plane that does not
record platform events yet.

## Types

| Family | Types | Read scope |
|---|---|---|
| release, promotion, gate, deploy, preview | `release.cut`, `release.promoted`, `release.rolled_back`, `promotion.refused`, `release.health_verdict`, `gate.recorded`, `deploy.failed`, `preview.created`, `preview.deleted` | `deploy:read` |
| site_audit | `site_audit.completed` | `deploy:read` |
| alert, issue | `alert.firing`, `alert.resolved`, `issue.new`, `issue.regressed`, `issue.spiking`, `issue.resolved`, `issue.assigned` | `obs:read` (every member of the org) |
| test_run, test | `test_run.recorded` (with `coverageDelta`), `test.flake_detected` | `tests:read` (a person: `deploy:read`) |
| vulnerability, sbom | `vulnerability.scan_completed`, `sbom.recorded` | `vuln:read` |

Types are only ever added. A control plane records each type once its
emitter ships, so an older one may serve the log with some families still
empty. A type this forge has no summary for is listed with its subject's
label; `show` prints its payload in full.

**Scopes.** A family the credential cannot read is left out of every answer,
never refused; only a credential that may read no family at all is refused,
and the refusal names the scope each requested family needs. A token or a
grant bound to some environments sees those environments' events only. An
empty answer says which scope a left-out family needs.

## What it is not

- Not telemetry: logs, traces and error groups are `forge obs`
  (`observability/query`); an `issue.*` event is the issue's transition, and
  `forge obs issue <id> <env>` is the issue.
- Not a deploy history: `forge env releases list <env>` is the ledger; events say
  what changed and when, across every env at once.
