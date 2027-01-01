"""
Positive test — forge.AgentEvents on every scope it attaches to resolves into
the release shape's `agent_events`, keyed by scope.

Pins:
  1. The env's declaration is `env`; a workload's, frontend's and database's
     (managed and schema-only; an
     ExternalDatabase is a forge.Database too) are keyed by name.
  2. An alert rule's is keyed by its alert name, a Telemetry's alert rule's
     too; a default's by the default's id.
  3. A disabled rule or default never fires, so its declaration is left out.
  4. `events` are sorted, and `events` / `min_severity` are present only when
     declared; `enabled` always is.
  5. Nothing else in the render carries it: the workload's spec does not.
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    control_plane = forge.ControlPlane {}
    agent_events = forge.AgentEvents {events = ["release.*", "issue.new", "alert.firing"]}
    workloads = [
        fw.Workload {
            name = "api"
            image = "ghcr.io/acme/api:v1"
            ports = [fw.Port {name = "http", port = 8080, expose = True}]
            runtime = forge.OnHosted {}
            agent_events = forge.AgentEvents {enabled = False}
        }
        fw.Workload {
            name = "worker"
            image = "ghcr.io/acme/worker:v1"
            runtime = forge.OnHosted {}
        }
    ]
    frontends = [forge.Frontend {
        name = "site"
        image = "ghcr.io/acme/site"
        path = "site"
        type = "vite"
        public_dir = "dist"
        runtime = forge.OnHosted {}
        agent_events = forge.AgentEvents {events = ["issue.*"]}
    }]
    databases = [forge.ManagedDatabase {name = "default", runtime = forge.OnHosted {}, agent_events = forge.AgentEvents {events = ["db.*"]}}]
    schema_only_databases = [forge.Database {name = "analytics", migrations = forge.DatabaseMigrations {dir = "analytics/migrations"}, agent_events = forge.AgentEvents {events = ["db.advisor_finding"]}}]
    observability = forge.Observability {
        alerts = forge.Alerts {
            rules = [
                forge.AlertRule {alert = "QueueDepthHigh", expr = "SELECT 1 AS value", agent_events = forge.AgentEvents {min_severity = "critical"}}
                forge.AlertRule {alert = "Retired", expr = "SELECT 1 AS value", enabled = False, agent_events = forge.AgentEvents {enabled = False}}
                forge.AlertRule {alert = "Plain", expr = "SELECT 1 AS value"}
            ]
            defaults = {
                "error-rate": forge.AlertDefault {agent_events = forge.AgentEvents {min_severity = "warning"}}
                "service-silent": forge.AlertDefault {enabled = False, agent_events = forge.AgentEvents {enabled = False}}
            }
        }
    }
})

_a = output.agent_events

assert_env = _a.env == {enabled = True, events = ["alert.firing", "issue.new", "release.*"]}
assert_workloads = _a.workloads == {api = {enabled = False}}
assert_frontends = _a.frontends == {site = {enabled = True, events = ["issue.*"]}}
assert_databases = _a.databases == {
    default = {enabled = True, events = ["db.*"]}
    analytics = {enabled = True, events = ["db.advisor_finding"]}
}
assert_alerts = _a.alerts == {QueueDepthHigh = {enabled = True, min_severity = "critical"}}
assert_alert_defaults = _a.alert_defaults == {"error-rate" = {enabled = True, min_severity = "warning"}}
assert_scopes = sorted([k for k in _a]) == ["alert_defaults", "alerts", "databases", "env", "frontends", "workloads"]
assert_not_in_spec = all w in output.workloads {"agent_events" not in w and "agent_events" not in (w.spec or {})}
