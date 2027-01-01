"""
Negative test — a HOSTED sidecar is refused what stays Full-only (ADR 0002 §3,
Restricted profile).

Reliant Cloud runs sidecars: the pod contract (VM boundary, egress, image admission,
the hardened securityContext, size band and meter) is per pod, so a sidecar is
classified field by field like the main container. A raw secretRef is
Full-only there, because a Secret name in a shared hosted namespace can address
platform-owned Secrets, and so it is in a sidecar's env too.

The KCL check is the author-time mirror; Go's
Workload.Validate(ProfileRestricted) is the real gate, server-side.
"""

# expect: api
# expect: sidecar proxy env PW (secretRef)
# expect: platform-owned Secrets

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [fw.Workload {
        name = "api"
        kind = "service"
        image = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        sidecars = [fw.Container {
            name = "proxy"
            image = "ghcr.io/acme/proxy@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
            env = [fw.EnvVar {name = "PW", secretRef = fw.SecretKeyRef {name = "platform-db", key = "pw"}}]
        }]
        runtime = forge.OnHosted {}
    }]
})
