"""
Positive test — Observability.exports fans the env's telemetry out to extra
backends besides `destination`.

The node agent's record carries each export with its signals resolved (a kind's
supported signals the env ships, unless the export names them) and its
credential as a reference. The projection `output.observability.exports`
carries the same for the local forwarder. Declaring none renders neither key.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

_bundle = lambda exports: [forge.TelemetryExport] -> forge.Bundle {
    forge.Bundle {
        project = "demo"
        env = "staging"
        required_secrets = [forge.ExternalSecret {name = "otlp-auth", namespace = "forge-observability", keys = ["headers"]}
            forge.ExternalSecret {name = "honeycomb", namespace = "forge-observability", keys = ["headers"]}
            forge.ExternalSecret {name = "sentry-export", namespace = "forge-observability", keys = ["token"]}
            forge.ExternalSecret {name = "datadog-key", namespace = "forge-observability", keys = ["api-key"]}]
        observability = forge.Observability {
            destination = forge.ObservabilityDestination {
                endpoint = "https://otlp.example.com"
                headers_secret = forge.ObservabilitySecretRef {name = "otlp-auth", key = "headers"}
            }
            signals = forge.ObservabilitySignals {metrics = False}
            exports = exports
        }
        workloads = [fw.Workload {name = "api", image = "localhost:5050/demo", runtime = forge.OnCluster {target = _k3d}}]
    }
}

_exports = [
    forge.TelemetryExport {
        name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"
        credential = forge.ObservabilitySecretRef {name = "honeycomb", key = "headers"}
    }
    forge.TelemetryExport {
        name = "errors", kind = "sentry", org_slug = "acme", signals = ["traces", "logs"]
        credential = forge.ObservabilitySecretRef {name = "sentry-export", key = "token"}
    }
    forge.TelemetryExport {
        name = "dd", kind = "datadog", site = "datadoghq.eu"
        credential = forge.ObservabilitySecretRef {name = "datadog-key", key = "api-key"}
    }
]

output = forge.render(_bundle(_exports))
_plain = forge.render(_bundle([]))

_agents = [m for m in output.manifests if m.kind == "ObservabilityAgent"]
_agent_exports = {x.name: x for x in _agents[0].spec.exports}
_declared = {x.name: x for x in output.observability.exports}

assert_one_agent_record = len(_agents) == 1
assert_record_carries_every_export = sorted(_agent_exports) == ["dd", "errors", "honeycomb"]
assert_otlp_protocol_defaults_to_http = _agent_exports["honeycomb"].protocol == "http/protobuf"
assert_credential_is_a_reference = _agent_exports["honeycomb"].credential.name == "honeycomb" and _agent_exports["honeycomb"].credential.key == "headers"
assert_default_signals_follow_the_env = _agent_exports["honeycomb"].signals == ["traces", "logs"]
assert_named_signals_are_kept = _agent_exports["errors"].signals == ["traces", "logs"]
assert_sentry_carries_org = _agent_exports["errors"].orgSlug == "acme"
assert_datadog_carries_site = _agent_exports["dd"].site == "datadoghq.eu"
assert_projection_carries_every_export = sorted(_declared) == ["dd", "errors", "honeycomb"]
assert_projection_resolves_signals = _declared["dd"].signals == ["traces", "logs"]
assert_destination_is_unchanged = _agents[0].spec.endpoint == "https://otlp.example.com" and _agents[0].spec.headersSecret.name == "otlp-auth"
assert_no_exports_renders_no_key = "exports" not in _plain.observability and "exports" not in [m for m in _plain.manifests if m.kind == "ObservabilityAgent"][0].spec
