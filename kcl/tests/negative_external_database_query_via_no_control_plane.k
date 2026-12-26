"""
Negative test — ExternalDatabase.query_via = "control_plane" names the server
`forge db query` asks, so the Bundle must declare control_plane.
"""

# expect: query_via = "control_plane" needs control_plane = forge.ControlPlane {}
# expect: ledger

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
    external_databases = [forge.ExternalDatabase {
        name = "ledger"
        service = "pgbouncer"
        database = "ledger"
        username = "ledger_ro"
        password_secret = "ledger-ro"
        query_via = "control_plane"
    }]
})
