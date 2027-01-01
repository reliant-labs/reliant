"""
Negative test — an export's credential nothing supplies to the node agent. The agent reads it through a
secretKeyRef; a Secret nobody provides leaves the DaemonSet in CreateContainerConfigError.
"""

# expect: Bundle.observability.exports credential(s)
# expect: honeycomb: honeycomb (key headers)
# expect: forge-observability

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    required_secrets = [forge.ExternalSecret {name = "otlp-auth", namespace = "forge-observability", keys = ["headers"]}]
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {
            endpoint = "https://otlp.example.com"
            headers_secret = forge.ObservabilitySecretRef {name = "otlp-auth", key = "headers"}
        }
        exports = [forge.TelemetryExport {
            name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"
            credential = forge.ObservabilitySecretRef {name = "honeycomb", key = "headers"}
        }]
    }
    workloads = [fw.Workload {name = "api", image = "localhost:5050/demo", runtime = forge.OnCluster {target = _k3d}}]
})
