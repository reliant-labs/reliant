"""
Positive test — a route check records the backend its HTTPRoute sends to, as
"<namespace>/<service>:<port>", so the uptime alert defaults can raise one
alert for a backend's checks that fail together:

  * two routes to one cluster workload share its backend (the port inferred
    from the workload's single port), whichever path each serves;
  * a route that names a Service directly records that Service and port;
  * a route to another port of the same workload is another backend;
  * a declared check with `route` records its route's backend, like a
    derived one; a declared url check records none.
"""

import forge

_target = forge.ClusterTarget {
    cluster = "gke_acme_us-central1_prod"
    namespace = "acme-prod"
}

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    cluster_target = _target
    workloads = [
        forge.Workload {
            name = "api"
            image = "ghcr.io/acme/api"
            ports = [{name = "http", port = 8080, expose = True}]
            runtime = forge.OnCluster {target = _target}
        }
        forge.Workload {
            name = "multi"
            image = "ghcr.io/acme/multi"
            ports = [{name = "http", port = 8080, expose = True}, {name = "admin", port = 9090, expose = True}]
            runtime = forge.OnCluster {target = _target}
        }
    ]
    gateways = [forge.Gateway {
        name = "public"
        host = "api.example.com"
        tls = forge.GatewayTLS {secret_name = "api-tls", cert_issuer = "letsencrypt"}
        listeners = [forge.GatewayListener {name = "https", port = 443, protocol = "HTTPS"}]
    }]
    http_routes = [
        forge.HTTPRoute {name = "api-v1", gateway = "public", listener = "https", workload = "api", path = "/v1"}
        forge.HTTPRoute {name = "api-v2", gateway = "public", listener = "https", workload = "api", path = "/v2"}
        forge.HTTPRoute {name = "billing", gateway = "public", listener = "https", service = "billing", port = 8443, path = "/billing"}
        forge.HTTPRoute {name = "multi-http", gateway = "public", listener = "https", workload = "multi", port = 8080, path = "/m"}
        forge.HTTPRoute {name = "multi-admin", gateway = "public", listener = "https", workload = "multi", port = 9090, path = "/admin"}
    ]
    uptime = forge.Uptime {
        checks = [
            forge.UptimeCheck {name = "api-health", route = "api-v1", expect_status = ["200"]}
            forge.UptimeCheck {name = "status", url = "https://api.example.com/health"}
        ]
    }
})

_by = {c.name: c for c in output.uptime_checks}

assert_shared_backend = _by["route-api-v1"].backend == "acme-prod/api:8080" and _by["route-api-v2"].backend == "acme-prod/api:8080"
assert_service_backend = _by["route-billing"].backend == "acme-prod/billing:8443"
assert_port_is_part_of_backend = _by["route-multi-http"].backend == "acme-prod/multi:8080" and _by["route-multi-admin"].backend == "acme-prod/multi:9090"
assert_declared_route_backend = _by["api-health"].backend == "acme-prod/api:8080"
assert_declared_url_no_backend = "backend" not in _by.status
