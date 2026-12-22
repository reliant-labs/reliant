"""Managed association publication rejects Android certificates on an iOS-only app."""
# expect: android_cert_fingerprints name Android signing certificates, but platform is 'ios'
import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "mobile", platform = "ios", app_id = "com.example.app", universal_link = "https://links.example.com/cb", android_cert_fingerprints = ["debug"], associated_site = "web"}]
})
