"""
Negative test — forge.ClientApp.attestation: android with ios facts.
"""

# expect: an android app attests with Play Integrity

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "shop", platform = "android", app_id = "com.example.shop", attestation = forge.ClientAppAttestation {mode = "audit", ios = forge.ClientAppAttestationIOS {team_id = "ABCDE12345"}, android = forge.ClientAppAttestationAndroid {cloud_project_number = "1", credential_secret = "S"}}}]
    }
})
