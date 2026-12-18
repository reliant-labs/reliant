"""
Negative test — a hosted workload cannot send app mail from a hosted Email
with no domain: app mail needs your own domain (only identity mail may use
the platform's fallback domain).
"""

# expect: forge.EmailRef 'mail' names a forge.Email with no domain

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [forge.Email {name = "mail"}]
    workloads = [fw.Workload {name = "api", image = _img, env = forge.email_env("MAIL", "mail"), runtime = forge.OnHosted {}}]
})
