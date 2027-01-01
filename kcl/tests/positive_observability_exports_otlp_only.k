"""
Positive test — an OTLP export on a compose-only env (no cluster workload, so
no node agent and no Secret to supply): the credential is a secret-store key
that `forge env up` hands the local forwarder, so the Bundle needs no
required_secrets entry for it.
"""

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [forge.TelemetryExport {
            name = "posthog", kind = "otlp", endpoint = "https://us.i.posthog.com/i", signals = ["logs"]
            credential = forge.ObservabilitySecretRef {name = "posthog", key = "headers"}
        }]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})

assert_projection_names_the_export = output.observability.exports[0].name == "posthog"
assert_only_logs = output.observability.exports[0].signals == ["logs"]
