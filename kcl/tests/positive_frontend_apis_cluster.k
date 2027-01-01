"""
Positive test — forge.ClusterWorkload in Frontend.apis: a hosted frontend
whose API runs on the control plane's own cluster.

  * hosted frontend + cluster workload renders `cluster_apis` {name:
    workload}, apart from `apis`, and no URL of any kind;
  * the SAME declaration is an ordinary named API where the workload is
    hosted too, and where the frontend is dev-served;
  * a frontend with no such entry renders no `cluster_apis` key.
"""

import forge
import forge.workloads as fw

_apis = {core = forge.ClusterWorkload {workload = "core-api"}, billing = "billing-api"}
_hub = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", platform = "amd64"}
_billing = fw.Workload {name = "billing-api", image = "ghcr.io/acme/billing", runtime = forge.OnHosted {}}

_site = lambda apis: any -> forge.Frontend {
    forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {}
        apis = apis
    }
}

_out = lambda core_runtime: any, apis: any -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        control_plane = forge.ControlPlane {}
        workloads = [
            fw.Workload {name = "core-api", image = "ghcr.io/acme/core:v1", runtime = core_runtime}
            _billing
        ]
        frontends = [_site(apis)]
    }).frontends[0]
}

_cluster = _out(forge.OnCluster {target = _hub}, _apis)
_hosted = _out(forge.OnHosted {}, _apis)
_plain = _out(forge.OnCluster {target = _hub}, {billing = "billing-api"})

_dev = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    workloads = [
        fw.Workload {name = "core-api", build = forge.GoBuild {cmd = "./cmd/core"}, runtime = forge.OnHost {listen_ports = [8085]}}
        fw.Workload {name = "billing-api", build = forge.GoBuild {cmd = "./cmd/billing"}, runtime = forge.OnHost {listen_ports = [8090]}}
    ]
    frontends = [forge.Frontend {
        name = "web", path = "frontends/web", type = "vite", port = 3000
        runtime = forge.OnHost {}
        apis = _apis
    }]
}).frontends[0]

assert_cluster_apart = _cluster.cluster_apis == {core = "core-api"} and _cluster.apis == {billing = "billing-api"}
assert_cluster_no_urls = _cluster.api_urls == {}
assert_hosted_target_is_ordinary = _hosted.apis == {core = "core-api", billing = "billing-api"} and "cluster_apis" not in _hosted
assert_undeclared_renders_no_key = "cluster_apis" not in _plain
assert_dev_is_ordinary = _dev.apis == {core = "core-api", billing = "billing-api"} and "cluster_apis" not in _dev
assert_dev_url = _dev.api_urls.core == "http://localhost:8085"
