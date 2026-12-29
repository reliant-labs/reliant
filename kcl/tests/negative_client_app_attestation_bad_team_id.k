"""
Negative test — forge.ClientApp.attestation: bad team id.
"""

# expect: must be the 10-character Apple Developer Team ID

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "shop", platform = "ios", app_id = "com.example.shop", attestation = forge.ClientAppAttestation {mode = "audit", ios = forge.ClientAppAttestationIOS {team_id = "abc"}}}]
    }
})
