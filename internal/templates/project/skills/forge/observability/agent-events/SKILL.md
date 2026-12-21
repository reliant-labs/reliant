---
name: observability/agent-events
description: forge.AgentEvents — which platform events of an env (releases, promotions, gates, verdicts, alerts, issues, tests) may reach Reliant automations, declared per env, workload, frontend, database, alert rule or default. It only narrows (no declaration = every event eligible) and never turns an automation on; every declaration on an event's path must admit it; recorded as shape.agent_events; enforced once the control plane advertises converges-agent-events.
---

# Platform events and automations: forge.AgentEvents

The control plane records a typed **platform event** for each state change of an env: a release cut or promoted, a gate, a health verdict, an alert firing or resolving, an issue new or regressed, a test run, and so on. A Reliant automation can be triggered by them, reading the feed with an `events:read` token. `forge.AgentEvents` says, in the repo, which of an env's events may reach automations at all:

```python
forge.Bundle {
    agent_events = forge.AgentEvents {events = ["release.*", "issue.*", "alert.firing"]}   # this env
    workloads = [api | {agent_events = forge.AgentEvents {events = ["issue.new"]}}]        # one workload
    observability = forge.Observability {alerts = forge.Alerts {
        rules = [forge.AlertRule {alert = "QueueDepthHigh", expr = "SELECT ...", agent_events = forge.AgentEvents {min_severity = "critical"}}]
        defaults = {"service-silent": forge.AlertDefault {agent_events = forge.AgentEvents {enabled = False}}}
    }}
}
```

- **It only narrows.** With no declaration anywhere every event is eligible. A declaration never turns an automation on: a person does that in Reliant, and the automation's own trigger filters further. KCL is repository content any pull request can change, so it can take events away from automations but never start one.
- **Where it attaches:** the env (`Bundle.agent_events`), a workload, a frontend, a database (managed, external or schema-only), an alert rule (`AlertRule.agent_events`) or one of forge's defaults (`AlertDefault.agent_events`).
- **Every declaration on the path must admit the event.** An alert of workload `api` must pass the env's, `api`'s and its rule's. A narrower scope never re-admits what a wider one excluded, so `forge.AgentEvents {enabled = False}` on `dev`'s Bundle keeps every dev event away from automations whatever the workloads declare.
- **Fields:** `enabled` (False lets nothing through), `events` (types as `<domain>.<event>` or `<domain>.*`, empty = all; the type names are the control plane's event catalog, so only the format is checked here), `min_severity` (critical, warning or info; reads only `alert.*` events, and an alert with no severity label is `warning`).
- **Ineligible is not dropped.** The event is still recorded and shown in the event explorer; it is marked ineligible and starts no automation.

It is recorded as `shape.agent_events` (`forge env shape <env> --json | jq .shape.agent_events`), each scope keyed by name (alert rules by alert name, defaults by id). `release.Shape.AgentEventEligible` is the one evaluation a control plane stamps events with.

**Declared, not yet enforced.** The declaration takes effect once the env's control plane converges it, which it says by advertising `converges-agent-events`. Until then it is recorded (a control plane that cannot decode it is sent the shape without it) and every event stays eligible, as with no declaration; `forge env deploy` warns once per env, naming the capability. Nothing is refused: the declaration only narrows.
