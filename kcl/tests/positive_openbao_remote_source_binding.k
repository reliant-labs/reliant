"""
Positive test — a source on cluster B is not granted to cluster A's namespace
of the same name. The store runs on the hub; `app` exists on the hub and on the
edge. The hub's `app` is granted only what the hub reads, the edge is granted
nothing (the component does not trust it) and the render says so, and the CA
and NetworkPolicy lists name no namespace for the edge's sake.

A second context that IS the store's cluster (connected_clusters names both
`hub`) stays bound, and so does a source on the store's own context.
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}
_edge = forge.ClusterTarget {cluster = "gke_edge", namespace = "edge", platform = "amd64", connected_cluster = "edge"}

_src = lambda secret: str, ns: str, stored: str, where: str -> forge.ExternalSecret {
    forge.ExternalSecret {
        name = secret
        namespace = ns
        keys = ["k"]
        source = forge.StoreSource {
            store = forge.OpenBaoStore {}
            data = {"k" = stored}
            cluster = where
        }
    }
}

_out = forge.render(forge.Bundle {
    project = "fixture"
    cluster_target = _hub
    connected_clusters = {"gke_hub_alias" = "hub"}
    gateways = [forge.Gateway {
        name = "public"
        listeners = [forge.GatewayListener {name = "https", port = 443, protocol = "HTTPS", hostname = "secrets.example.com", tls = forge.GatewayTLS {cert_issuer = "letsencrypt", secret_name = "secrets-tls"}}]
    }]
    openbao = forge.OpenBao {public = forge.OpenBaoPublic {host = "secrets.example.com", gateway = "public"}}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}, forge.ExternalSecretsOperator {cluster = _edge}]
    required_secrets = [
        _src("on-hub", "app", "HUB_NAME", "gke_hub")
        _src("on-alias", "aliased", "ALIAS_NAME", "gke_hub_alias")
        _src("on-edge", "app", "EDGE_NAME", "gke_edge")
        _src("edge-only", "far", "FAR_NAME", "gke_edge")
    ]
})

_spec = [m for m in _out.manifests if m.kind == "OpenBao"][0].spec
_bindings = _spec.access.bindings

assert_only_the_store_clusters_bindings = [b.namespace for b in _bindings] == ["aliased", "app"] and all b in _bindings { b.cluster == "hub" }
assert_hub_namespace_reads_only_its_own = [b.names for b in _bindings if b.namespace == "app"] == [["HUB_NAME"]]
assert_no_remote_namespace_published = "far" not in _spec.caNamespaces and "far" not in _spec.ingressNamespaces
assert_the_untrusted_cluster_is_named = len([w for w in _out.openbao.warnings if "cluster 'edge'" in w and "trusted_clusters" in w and "ExternalSecrets: edge-only, on-edge" in w]) == 1
assert_the_stores_own_cluster_is_not_warned = len([w for w in _out.openbao.warnings if "cluster 'hub'" in w]) == 0
