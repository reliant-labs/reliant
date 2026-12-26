"""
Positive test — exports in an env whose workloads all run on forge.OnHosted.
Their telemetry goes to the platform's gateway, so forge renders no collector
for them and the env needs no `destination`: the render carries the exports
in `output.observability.exports`, which the release shape records
(Shape.TelemetryExports) for the gateway to forward. Whether the control plane
forwards them is checked at deploy (forwards-telemetry-exports), not here: a
render cannot know which control plane it deploys to. The credential is a
reference; its `key` names the value in the env's secret store.
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        exports = [
            forge.TelemetryExport {
                name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"
                credential = forge.ObservabilitySecretRef {name = "honeycomb", key = "HONEYCOMB_HEADERS"}
            }
            forge.TelemetryExport {
                name = "errors", kind = "sentry", org_slug = "acme"
                credential = forge.ObservabilitySecretRef {name = "sentry", key = "SENTRY_AUTH_TOKEN"}
            }
        ]
    }
    workloads = [fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}]
})

_declared = {x.name: x for x in output.observability.exports}

assert_exports_rendered_for_the_shape = sorted(_declared) == ["errors", "honeycomb"]
assert_credential_is_a_store_name = _declared["honeycomb"].credential.key == "HONEYCOMB_HEADERS"
assert_signals_resolved = _declared["errors"].signals == ["traces", "logs"]
assert_no_node_agent_for_hosted = len([m for m in output.manifests if m.kind == "ObservabilityAgent"]) == 0
