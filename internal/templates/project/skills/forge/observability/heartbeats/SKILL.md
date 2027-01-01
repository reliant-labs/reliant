---
name: observability/heartbeats
description: Check-in monitors for scheduled jobs forge does not run or cannot see run (pg_cron, GitHub Actions schedules, Supabase cron, a nightly script) — forge.Heartbeat on Alerts.heartbeats, the HeartbeatMissed default it arms, forge obs checkin (or the raw OTLP record for curl and pg_cron), and how to tune and route it.
keywords:
  - cron monitoring
  - cron job monitoring
  - dead man's switch
  - missed scheduled job
  - cronitor
  - healthchecks.io
---

# Heartbeats: is the nightly job still running?

A cron job forge deploys is already watched: the `cron-run-failed` and
`cron-missed-schedule` defaults read the Kubernetes events its runs leave
(`observability/alerts`). A job forge does **not** run — a `pg_cron` job in
your database, a GitHub Actions `schedule:`, a Supabase cron, a simulation on a
build machine — leaves nothing forge can see. So it reports in: a
**heartbeat**.

## Which envs can use one

An env with a control plane that **`forge env deploy` deploys**: hosted, on a
cluster you run, or through your own tool's `forge.OnExternal` hooks. The
deploy records the env's declaration, and the control plane reads the
heartbeats from it.

**A monitoring-only env cannot.** `forge obs init` and `forge release record`
do not send heartbeats, so a `heartbeats:` block in `deploy/envs/<env>.yaml`
passes `forge env validate` and check-ins are stored, but `HeartbeatMissed`
never fires. There, log an ERROR with `exception.*` when a run fails, which
becomes an issue (`observability/instrument`). That catches a run that fails,
not one that never starts: watch for those in the scheduler itself.

## Declare it

```python
observability = forge.Observability {
    alerts = forge.Alerts {
        heartbeats = [
            forge.Heartbeat {name = "nightly-recompute", every = "24h", grace = "30m"}
            forge.Heartbeat {name = "balance-sims", every = "6h", grace = "1h"}
            forge.Heartbeat {name = "weekday-sync", schedule = "0 6 * * 1-5", timezone = "Europe/Berlin", grace = "1h"}
        ]
    }
}
```

| Field | Meaning |
|---|---|
| `name` | what the job checks in as: lowercase letters, digits, `_`, `.`, `-`; unique in the env |
| `every` | the longest normal gap between two runs (`24h` for a daily job); s, m and h |
| `schedule` | instead of `every`: the job's cron expression (`0 6 * * 1-5`, or `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`). Each run it names is due, and missed when no `ok` arrives after it within `grace` |
| `timezone` | the IANA zone `schedule` is read in (default `UTC`) |
| `grace` | how late a run may be before it counts as missed (default `10m`) |

Set `every` or `schedule`, not both. A schedule suits an uneven one: a weekday
job's longest gap is Friday to Monday, so `every = "72h"` would notice a missed
Tuesday run only on Friday, where `schedule` notices it an hour after 06:00.
Give `schedule` the job's own cron line, in the zone its scheduler runs in
(GitHub Actions and pg_cron: UTC).

Render refuses a duplicate name, a bad name, a duration that is not one (`1d`
is refused: write `24h`), `@every` as a schedule (that is `every`), a zone that
is not an IANA name, and a schedule whose runs can be more than 31 days apart
(a monthly job fits). The env must keep logs as long as its longest gap plus
`grace`.

Heartbeats arm immediately: a name with no successful check-in is missed on
its first evaluation, not after a window measured from declaration. Before
enabling the monitor, run the job successfully and send its initial `ok`
check-in (using the same env and name). Then declare and deploy the heartbeat
within `every` + `grace` of that check-in (with a schedule: before its next run
is due and `grace` has passed). The budget starts at the last `ok`, not at
deployment.

## Check in

When the job finishes it sends ONE OTLP log record on the env's telemetry, with
the attributes `checkin.name` = the heartbeat's name and `checkin.status` = `ok`
or `error`, and the resource attribute `deployment.environment.name` = the env.

The CLI sends it from the standard OTLP variables, so it needs no forge
sign-in, only the ingest token the app already sends telemetry with
(`forge obs tokens create <env> --name <job>` mints one for a job outside the
env):

```bash
forge obs checkin prod nightly-recompute                      # ok
forge obs checkin prod nightly-recompute --status error --message "sync failed"
forge obs checkin prod balance-sims -- python sims.py         # runs it; ok on exit 0, else error
```

With a command after `--` it runs the command (stdin, stdout and stderr passed
through), records `checkin.exit_code` and `checkin.duration_ms`, and exits with
the command's own status: the check-in never changes the job's outcome, and one
that could not be sent is a warning on stderr. Without a command it exits 0
when sent, 1 on a bad name or status, 2 when it could not send (no
`OTEL_EXPORTER_OTLP_ENDPOINT`, unreachable, refused).

The endpoint is `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` (a full URL) or
`OTEL_EXPORTER_OTLP_ENDPOINT` + `/v1/logs`; the headers
`OTEL_EXPORTER_OTLP_LOGS_HEADERS` or `OTEL_EXPORTER_OTLP_HEADERS`.
`service.name` is `OTEL_SERVICE_NAME` (default `checkin`), and other
`OTEL_RESOURCE_ATTRIBUTES` are kept; `deployment.environment.name` is always the
env argument. An ok check-in is INFO, an error one WARN: a failed run is the
heartbeat's to report, not an issue of the code.

### GitHub Actions

```yaml
on:
  schedule: [{cron: "0 */6 * * *"}]
jobs:
  sims:
    runs-on: ubuntu-latest
    env:
      OTEL_EXPORTER_OTLP_ENDPOINT: ${{ vars.OTEL_EXPORTER_OTLP_ENDPOINT }}
      OTEL_EXPORTER_OTLP_HEADERS: ${{ secrets.OTEL_EXPORTER_OTLP_HEADERS }}
    steps:
      - uses: actions/checkout@v4
      - run: npx -y @reliantlabs/forge obs checkin prod balance-sims -- python sims.py
```

### Without the CLI: the raw record (curl, pg_cron)

Any OTLP/HTTP JSON client can send it. With curl:

```bash
curl -sf "$OTEL_EXPORTER_OTLP_ENDPOINT/v1/logs" \
  -H "Content-Type: application/json" -H "Authorization: Bearer $INGEST_TOKEN" \
  -d '{"resourceLogs":[{"resource":{"attributes":[
        {"key":"service.name","value":{"stringValue":"checkin"}},
        {"key":"deployment.environment.name","value":{"stringValue":"prod"}}]},
      "scopeLogs":[{"logRecords":[{"timeUnixNano":"'"$(date +%s)"'000000000","severityNumber":9,
        "body":{"stringValue":"forge.checkin nightly-recompute ok"},
        "attributes":[
          {"key":"checkin.name","value":{"stringValue":"nightly-recompute"}},
          {"key":"checkin.status","value":{"stringValue":"ok"}}]}]}]}]}'
```

The header carrying the token is whatever `OTEL_EXPORTER_OTLP_HEADERS` names
for your env. Always send `timeUnixNano`: the alert reads check-ins by time.

From Postgres, after the job's own statement in the same `pg_cron` command,
with the `pg_net` extension (Supabase has both):

```sql
select cron.schedule('nightly-recompute', '0 3 * * *', $$
  select recompute_rankings();
  select net.http_post(
    url := 'https://<your OTLP endpoint>/v1/logs',
    headers := jsonb_build_object('Content-Type', 'application/json', 'Authorization', 'Bearer <ingest token>'),
    body := jsonb_build_object('resourceLogs', jsonb_build_array(jsonb_build_object(
      'resource', jsonb_build_object('attributes', jsonb_build_array(
        jsonb_build_object('key', 'deployment.environment.name', 'value', jsonb_build_object('stringValue', 'prod')))),
      'scopeLogs', jsonb_build_array(jsonb_build_object('logRecords', jsonb_build_array(jsonb_build_object(
        'timeUnixNano', (extract(epoch from clock_timestamp()) * 1e9)::bigint::text,
        'severityNumber', 9,
        'attributes', jsonb_build_array(
          jsonb_build_object('key', 'checkin.name', 'value', jsonb_build_object('stringValue', 'nightly-recompute')),
          jsonb_build_object('key', 'checkin.status', 'value', jsonb_build_object('stringValue', 'ok'))))))))))
  );
$$);
```

A failing `recompute_rankings()` aborts the command, so no `ok` is sent and the
heartbeat goes missed. Keep the token in a Vault secret
(`vault.decrypted_secrets`) rather than in the job text where you can.

## What fires

The generated default **`heartbeat`** raises **`HeartbeatMissed`**, one
instance per heartbeat (label `heartbeat`), while:

| `reason` | When |
|---|---|
| `missed` | no `ok` check-in in the last `every` + `grace` (with a schedule: since the last run that was due at least `grace` ago), including a heartbeat that never checked in (missed immediately on its first evaluation) |
| `failed` | its newest check-in is `error` |

`value` is the seconds since the last `ok` check-in (the whole lookback when
there was none). The next `ok` clears it. It reads `otel_logs` of this env only,
so an env that opts out of logs (`signals.logs = False`) has no heartbeat
alert, and render says so.

Tune it like any default, and route on its labels:

```python
alerts = forge.Alerts {
    heartbeats = [...]
    defaults = {"heartbeat": forge.AlertDefault {labels = {severity = "critical"}, "for" = "5m"}}
    routes = [
        forge.AlertRoute {match = {alertname = "HeartbeatMissed", heartbeat = "nightly-recompute"}, receiver = "oncall"}
        forge.AlertRoute {match = {}, receiver = "slack"}
    ]
}
```

It works on a deployed env with no forge services at all (a static site): the
default reads only the env's declaration. Locally,
`forge obs alerts check` evaluates it once against the ClickStack.
