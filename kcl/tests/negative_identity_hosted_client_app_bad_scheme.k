"""
Negative test — a mobile app whose app_id has no reverse-domain scheme cannot sign in on a hosted identity, and the render says so instead of dropping the app.
"""

# expect: no valid private-use redirect scheme

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "admin"}]}
    client_apps = [forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "acme", sign_in = True}]
    workloads = [fw.Workload {name = "api", kind = "service", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}, ports = [fw.Port {name = "http", port = 8080, expose = True}]}]
})
