"""
Positive test — a hosted workload mounts its own size-limited emptyDir (owner
decision 2026-12-17): the writable path an app needs under the hosted
read-only root filesystem (a Dockerfile VOLUME, SQLite beside the code). It
rides the spec the hosted provider publishes, as declared.
"""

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
        runtime = forge.OnHosted {}
        volumes = [fw.Volume {name = "scratch-1", mountPath = "/var/opt/memos", source = fw.VolumeSource {emptyDir = fw.EmptyDirVolumeSource {sizeLimitBytes = forge.mib(256)}}}]
    }]
})

assert_scratch_volume = output.workloads[0].spec.volumes == [{"name": "scratch-1", "mountPath": "/var/opt/memos", "source": {"emptyDir": {"sizeLimitBytes": 268435456}}}]
