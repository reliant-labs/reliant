"""
Negative test — a CA on Cloud SQL storage is refused: the proxy authenticates
the instance, and the hop to it is loopback.
"""

# expect: verify the certificate of a host

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    openbao = forge.OpenBao {
        storage = forge.OpenBaoPostgres {password = forge.BootstrapSecret {name = "p"}, cloudsql_instance = "a:b:c", gcp_service_account = "x@y.iam.gserviceaccount.com", ca_configmap = "pg-ca"}
    }

})
