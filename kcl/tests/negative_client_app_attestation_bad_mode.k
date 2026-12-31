"""
Negative test — forge.ClientApp.attestation: bad mode.
"""

# expect: mode 'strict' must be off, audit or enforce

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "shop", platform = "ios", app_id = "com.example.shop", attestation = forge.ClientAppAttestation {mode = "strict"}}]
    }
})
