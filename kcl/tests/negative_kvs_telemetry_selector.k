"""
Negative test — a key-value store's telemetry targets the store's own pod,
so it may not name pods of its own with a selector.
"""

# expect: telemetry targets this store's pod itself

import forge

_bad = forge.KeyValueStore {
    name = "queue"
    runtime = forge.OnHosted {}
    telemetry = forge.Telemetry {
        selector = {"app" = "other"}
        checks = [forge.HealthCheck {port = "valkey"}]
    }
}
