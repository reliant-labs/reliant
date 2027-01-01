"""
Negative test — forge.ClientApp.attestation: rn without facts.
"""

# expect: a react-native app names the platforms

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "shop", platform = "react-native", app_id = "com.example.shop", attestation = forge.ClientAppAttestation {mode = "enforce"}}]
    }
})
