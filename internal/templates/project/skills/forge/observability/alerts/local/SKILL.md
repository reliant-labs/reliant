---
name: observability/alerts/local
description: Alerts on your machine — `forge env up` runs a continuous evaluator (`forge obs alerts run`) and a local Alertmanager rendered by the control plane's own renderer (forge/pkg/alerting/amconfig), the `reliant-inapp` sink writing `.forge/logs/<env>/alerts.log`, local `forge.AlertReceiver` entries (webhook, Slack, PagerDuty, Autopilot) with secrets from the env's secret store, localhost rewriting, and how to check or turn it off.
---

# Alerts fire locally too

`forge env up dev` closes the loop on your machine, with the same routing as production:

- **`alerts`** (a host workload in `deploy/kcl/dev/main.k`, running `forge obs alerts run`) evaluates the env's rules continuously against the local ClickStack, `for` applied, and posts what fires to the local Alertmanager. It labels alerts `reliant_org_id="local"`, `reliant_env_id=<env>`.
- **`alertmanager`** (docker-compose.yml) routes them. `forge env up` renders its configuration into `.forge/observability/alertmanager/` with **`forge/pkg/alerting/amconfig`**, the renderer the control plane uses for every org. So a route that reaches `hook` here reaches `hook` there.
- **`reliant-inapp`** is always present, and locally it is the evaluator's own sink. Every alert it receives becomes one INFO record in **`.forge/logs/dev/alerts.log`** (JSON, like every forge process's log, so the collector stores it at its real level), whose message reads:

  ```
  ALERT firing   OrdersBacklog severity=critical service=orders — orders backlog is 812
  ```

  `forge obs logs dev --service alerts` lists them; `grep 'ALERT firing' .forge/logs/dev/alerts.log` finds them on disk. They are not issues: the fault an alert reports is logged by the service that has it.

Other receivers are declared on the env as `forge.AlertReceiver` entries. Only local stacks use them: a hosted env's receivers live in the control-plane console, and this list is ignored there.

```python
alerts = forge.Alerts {
    receivers = [
        forge.AlertReceiver {name = "hook", type = "webhook", url = "http://localhost:9999/alerts"}
        forge.AlertReceiver {name = "slack", type = "slack", secret = "SLACK_WEBHOOK_URL"}
        forge.AlertReceiver {name = "autopilot", type = "autopilot", url = "http://localhost:8080/hooks/<id>", secret = "AUTOPILOT_TOKEN"}
    ]
    routes = [
        forge.AlertRoute {match = {severity = "critical"}, receiver = "hook", continue = True}
        forge.AlertRoute {match = {}, receiver = "reliant-inapp"}
    ]
}
```

- **`secret` names a key in the env's secret store**, never a value: `forge secret set --env dev SLACK_WEBHOOK_URL` (the value is read from stdin).
  - forge writes the value as a file that the config references through `*_file`. The value never enters KCL or the config.
  - A key that is missing leaves its receiver out, and `forge env up` names the key and the fix.
- **Localhost URLs are rewritten for the container.** forge rewrites `localhost` / `127.0.0.1` to `host.docker.internal`, because Alertmanager runs in a container. A receiver on your machine must therefore listen on `0.0.0.0`.
- **`autopilot` observes rather than routes.** Each alert whose `severity` is in `severities` (default `critical`, `error`), or whose alertname is in `always_alertnames` (the issue alerts), reaches the automation. The alert then carries on through your routes. No route names an autopilot receiver.
- **A route to a receiver this env lacks is dropped and reported.** The default `slack` route, with no `slack` receiver declared, is the usual example. It is reported as `not routed: …` and does not fail anything.

Check: `curl -s localhost:<alertmanager port>/api/v2/alerts` shows what is active and which receivers it reached. The port is in the `forge env up` summary. To turn local delivery off, drop the `alerts` and `alertmanager` workloads. `forge obs alerts check` (evaluate once, print what returns now) works either way.
