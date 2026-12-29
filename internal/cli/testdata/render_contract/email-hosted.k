"""
render contract — forge.Email on forge.OnHosted: the sender renders as an
`emails` entry (the ManagedEmail spec the hosted provider publishes), and a
hosted workload's forge.email_env keeps every fact a reference, `emailRef
{name, key}`, read from the Secret the platform writes.
"""
# kcl-args: env="prod"

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [forge.Email {name = "mail", domain = "mail.acme.com", from_name = "Acme", from_local = "hello", reply_to = "support@acme.com"}]
    workloads = [fw.Workload {
        name = "api"
        image = _img
        env = forge.email_env("MAIL", "mail")
        runtime = forge.OnHosted {}
    }]
})
