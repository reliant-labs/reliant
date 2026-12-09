"""
Negative test — a hosted workload sends mail only by submission: an
EmailOnSMTP on port 25 (relay between mail servers) is refused for a hosted
referrer.
"""

# expect: is on forge.EmailOnSMTP port 25 and is read by a workload on forge.OnHosted
# expect: port 587
# expect: never 25

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_smtp = forge.EmailOnSMTP {host = "mx.acme.com", port = 25, username = forge.ManagedSecret {name = "SMTP_USERNAME"}, password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", runtime = _smtp}]
    workloads = [fw.Workload {name = "api", image = _img, env = forge.email_env("MAIL", "mail"), runtime = forge.OnHosted {}}]
})
