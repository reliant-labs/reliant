"""
Negative test — with no web frontend the broker serves the sign-in pages, so its workload must have a public origin a hosted instance can name.
"""

# expect: has no web frontend

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "admin"}]}
    client_apps = [forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.mobile", sign_in = True}]
    workloads = [fw.Workload {name = "api", kind = "service", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
