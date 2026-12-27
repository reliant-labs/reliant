"""
Positive test — what an env that enables admin actions renders onto its
workloads. Each forge-built service on a cluster or hosted runtime whose
process serves an admin action (forge binds `forge_admin_serves` from the
project's manifest and service catalog: here the module binary acme's
`server` process) gets the internal admin listener's port (forge-admin, 9444, h2c, never exposed) and its
env (FORGE_ADMIN_ADDR, the operator keys, issuer and audience: files from the
admin_jwks Secret on a cluster, managed secrets on hosted, all optional), and
each cluster namespace running one gets one admin_jwks control-plane Secret. A
worker, a third-party image, a service running another process of the binary
(`web`) or another binary (`tools`), and every workload of an env that does
not enable admin actions get none of it.
"""
# kcl-args: forge_admin_serves="{\"binary\":\"acme\",\"commands\":[[\"server\"]]}"

import forge
import forge.workloads as fw

_dev = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev", connected_cluster = "acme-dev"}
_build = forge.GoBuild {cmd = "./cmd/acme"}
_workloads = lambda rt: any -> [any] {
    [
        fw.Workload {name = "api", image = "ghcr.io/acme/api", build = _build, args = ["server"], ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = rt}
        fw.Workload {name = "jobs", kind = "worker", image = "ghcr.io/acme/api", build = _build, args = ["jobs"], runtime = rt}
        fw.Workload {name = "cache", image = "ghcr.io/acme/redis:7", ports = [fw.Port {name = "redis", port = 6379}], runtime = rt}
        fw.Workload {name = "web", image = "ghcr.io/acme/api", build = _build, args = ["web"], ports = [fw.Port {name = "http", port = 8081}], runtime = rt}
        fw.Workload {name = "tools", image = "ghcr.io/acme/api", build = _build, command = ["/app/acmectl"], args = ["server"], ports = [fw.Port {name = "http", port = 8082}], runtime = rt}
    ]
}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, impersonation = True}
    workloads = _workloads(forge.OnCluster {target = _dev})
})

_hosted = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    admin_actions = forge.AdminActions {enabled = True, port = 9555}
    workloads = _workloads(forge.OnHosted {})
})

_off = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = False}
    workloads = _workloads(forge.OnCluster {target = _dev})
})

_config_map = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, keys_object = "config_map"}
    workloads = _workloads(forge.OnCluster {target = _dev})
})

_spec = lambda out: any, name: str -> any {
    {w.name: w for w in out.workloads}[name].spec
}
_env = lambda out: any, name: str -> {str:} {
    {e.name: e for e in (_spec(out, name).env or [])}
}
_admin_port = lambda out: any, name: str -> [any] {
    [p for p in (_spec(out, name).ports or []) if p.name == "forge-admin"]
}
_admin_cps = lambda out: any -> [any] {
    [s for s in (out.control_plane_secrets or []) if s.kind == "admin_jwks"]
}

_api = _env(output, "api")
_vol = [v for v in (_spec(output, "api").volumes or []) if v.name == "forge-admin"]

assert_admin_port = _admin_port(output, "api") == [{"name": "forge-admin", "port": 9444, "protocol": "tcp", "appProtocol": "h2c"}]
assert_declared_port_kept_first = _spec(output, "api").ports[0].name == "http" and _spec(output, "api").ports[0].expose == True
assert_addr = _api["FORGE_ADMIN_ADDR"].value == ":9444"
assert_impersonation = _api["FORGE_ADMIN_IMPERSONATION"].value == "true"
assert_cluster_reads_files = _api["FORGE_ADMIN_JWKS_FILE"].value == "/var/run/secrets/forge/admin/jwks.json" and _api["FORGE_ADMIN_ISSUER_FILE"].value == "/var/run/secrets/forge/admin/issuer" and _api["FORGE_ADMIN_AUDIENCE_FILE"].value == "/var/run/secrets/forge/admin/audience"
assert_cluster_volume_optional = len(_vol) == 1 and _vol[0].mountPath == "/var/run/secrets/forge/admin" and _vol[0].source.secret.name == "forge-admin-jwks" and _vol[0].source.secret.optional == True and [i.key for i in _vol[0].source.secret.items] == ["audience", "issuer", "jwks.json"]
assert_one_admin_jwks_secret = len(_admin_cps(output)) == 1 and _admin_cps(output)[0].name == "forge-admin-jwks" and _admin_cps(output)[0].namespace == "acme-dev" and _admin_cps(output)[0].keys == ["audience", "issuer", "jwks.json"]
assert_worker_has_none = len(_admin_port(output, "jobs")) == 0 and "FORGE_ADMIN_ADDR" not in _env(output, "jobs")
assert_other_process_has_none = len(_admin_port(output, "web")) == 0 and "FORGE_ADMIN_ADDR" not in _env(output, "web") and len([v for v in (_spec(output, "web").volumes or []) if v.name == "forge-admin"]) == 0
assert_other_binary_has_none = len(_admin_port(output, "tools")) == 0 and "FORGE_ADMIN_ADDR" not in _env(output, "tools")
assert_third_party_has_none = len(_admin_port(output, "cache")) == 0 and "FORGE_ADMIN_ADDR" not in _env(output, "cache")

_h = _env(_hosted, "api")
assert_hosted_port = _admin_port(_hosted, "api")[0].port == 9555 and _h["FORGE_ADMIN_ADDR"].value == ":9555"
assert_hosted_reads_managed_secrets = _h["FORGE_ADMIN_JWKS"].managedSecret.name == "RELIANT_ADMIN_JWKS" and _h["FORGE_ADMIN_JWKS"].managedSecret.optional == True and _h["FORGE_ADMIN_ISSUER"].managedSecret.name == "RELIANT_ADMIN_ISSUER" and _h["FORGE_ADMIN_AUDIENCE"].managedSecret.name == "RELIANT_ADMIN_AUDIENCE"
assert_hosted_no_files_no_volume = "FORGE_ADMIN_JWKS_FILE" not in _h and len([v for v in (_spec(_hosted, "api").volumes or []) if v.name == "forge-admin"]) == 0
assert_hosted_no_impersonation_unless_opted_in = "FORGE_ADMIN_IMPERSONATION" not in _h
assert_hosted_no_cluster_secret = len(_admin_cps(_hosted)) == 0

assert_disabled_renders_no_port = len(_admin_port(_off, "api")) == 0
assert_disabled_renders_no_env = len([k for k, _ in _env(_off, "api") if k.startswith("FORGE_ADMIN_")]) == 0
assert_disabled_renders_no_secret = len(_admin_cps(_off)) == 0

_cm_vol = [v for v in (_spec(_config_map, "api").volumes or []) if v.name == "forge-admin"]
assert_config_map_volume_optional = len(_cm_vol) == 1 and _cm_vol[0].mountPath == "/var/run/secrets/forge/admin" and _cm_vol[0].source.configMap.name == "forge-admin-jwks" and _cm_vol[0].source.configMap.optional == True and [i.key for i in _cm_vol[0].source.configMap.items] == ["audience", "issuer", "jwks.json"]
assert_config_map_volume_no_secret = _cm_vol[0].source.secret == Undefined
assert_config_map_reads_the_same_files = _env(_config_map, "api")["FORGE_ADMIN_JWKS_FILE"].value == _api["FORGE_ADMIN_JWKS_FILE"].value
assert_config_map_delivery_recorded = len(_admin_cps(_config_map)) == 1 and _admin_cps(_config_map)[0].name == "forge-admin-jwks" and _admin_cps(_config_map)[0].object == "config_map"
assert_secret_delivery_record_unchanged = _admin_cps(output)[0].object == Undefined or _admin_cps(output)[0].object == None
