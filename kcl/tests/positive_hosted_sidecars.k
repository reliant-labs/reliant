"""
Positive test — the HOSTED runtime runs sidecars (ADR 0002 §3).

The hosted pod contract is per pod: the VM boundary (runtime class), the
namespace's egress policy and Pod Security level, image admission and pull
policy, the hardened securityContext forge renders onto every container, and
the size band, quota and meter that sum every container's request. So a
sidecar, plain or native, renders on OnHosted like the main container, and its
spec is published as declared. A cron's must be native
(negative_runtime_mask_hosted_cron_sidecars.k), and Full-only env channels stay
refused inside a sidecar (negative_runtime_mask_hosted_sidecar_secret_ref.k).
"""

import forge
import forge.workloads as fw
import forge.tiers

# The deprecated lookup remains a key, with the empty (admitted) reason.
assert_legacy_sidecars_lookup = tiers.RESTRICTED_FIELD_REASONS["sidecars"] == ""

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_proxy = "ghcr.io/acme/proxy@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [
        fw.Workload {
            name = "api"
            kind = "service"
            image = _img
            ports = [fw.Port {name = "http", port = 8080, expose = True}]
            sidecars = [fw.Container {
                name = "proxy"
                image = _proxy
                args = ["--listen=:9000"]
                env = [fw.EnvVar {name = "TOKEN", managedSecret = fw.ManagedSecretRef {name = "PROXY_TOKEN"}}]
                ports = [fw.Port {name = "admin", port = 9000}]
                resources = fw.Resources {cpuRequestMillicores = 125, memoryRequestBytes = forge.mib(512)}
            }]
            runtime = forge.OnHosted {}
        }
        fw.Workload {
            name = "nightly"
            kind = "cron"
            image = _img
            args = ["sweep"]
            schedule = "@daily"
            sidecars = [fw.Container {name = "shipper", image = _proxy, native = True}]
            runtime = forge.OnHosted {}
        }
    ]
})

_w = {w.name: w for w in output.workloads}

assert_service_published_hosted = _w["api"].runtime.type == "hosted"
assert_sidecar_in_spec = _w["api"].spec.sidecars[0].name == "proxy" and _w["api"].spec.sidecars[0].image == _proxy
assert_sidecar_env_in_spec = _w["api"].spec.sidecars[0].env[0].managedSecret.name == "PROXY_TOKEN"
assert_native_sidecar_in_cron = _w["nightly"].spec.sidecars[0].native == True
