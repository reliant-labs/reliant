"""
Negative test — ExternalDatabase.query_via is an enum: a value that is neither
port_forward nor control_plane is refused, naming both.
"""

# expect: ExternalDatabase 'ledger'.query_via 'server' is not one of
# expect: port_forward
# expect: control_plane

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    cluster_target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
    external_databases = [forge.ExternalDatabase {
        name = "ledger"
        service = "pgbouncer"
        database = "ledger"
        username = "ledger_ro"
        password_secret = "ledger-ro"
        query_via = "server"
    }]
})
