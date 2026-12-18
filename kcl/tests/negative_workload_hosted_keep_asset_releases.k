"""
Negative test — keep_asset_releases on a WORKLOAD's forge.OnHosted binding.

OnHosted is the runtime workloads and frontends both bind; asset retention
is a frontend's, and a workload serves no static assets. Refused, naming the
field, rather than silently ignored.
"""

# expect: workload 'api' cannot run on the hosted runtime
# expect: keep_asset_releases
# expect: a workload serves no static assets

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api:v1", runtime = forge.OnHosted {keep_asset_releases = 4}}]
})
