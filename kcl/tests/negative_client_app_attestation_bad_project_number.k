"""
Negative test — forge.ClientApp.attestation: bad project number.
"""

# expect: must be the numeric Google Cloud project number

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "shop", platform = "android", app_id = "com.example.shop", attestation = forge.ClientAppAttestation {mode = "audit", android = forge.ClientAppAttestationAndroid {cloud_project_number = "my-project", credential_secret = "S"}}}]
    }
})
