"""
Negative test — the HOSTED runtime refuses a Secret volume (ADR 0002 §3,
Restricted profile): it reads a namespace object the workload's author did not
write. Only an emptyDir, size-limited, is a hosted volume.
"""

# expect: api
# expect: volumes[key] (secret)

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [_w | {runtime = forge.OnHosted {}} if not _w.runtime else _w for _w in [fw.Workload {
        name = "api"
        kind = "service"
        image = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        volumes = [fw.Volume {name = "key", mountPath = "/etc/key", source = fw.VolumeSource {secret = fw.SecretVolumeSource {name = "k"}}}]
    }]]
})
