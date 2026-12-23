"""
Negative test — a certificate fingerprint is 32 colon-separated hex bytes.
"""

# expect: android_cert_fingerprints must be SHA-256 fingerprints

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "android", app_id = "com.corewake.app", android_cert_fingerprints = ["abc"]}]
})
