"""
Negative test — a HANDOFF_REDIRECTS written by hand that lacks a declared app's redirect would make that app's sign-in fail at runtime, so it is refused.
"""

# expect: does not allow what forge.ClientApp declares

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "admin"}]}
    client_apps = [forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.mobile", sign_in = True}]
    workloads = [fw.Workload {name = "api", kind = "service", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}, ports = [fw.Port {name = "http", port = 8080, expose = True}], env = {HANDOFF_REDIRECTS = "com.acme.other:/cb"}}]
})
