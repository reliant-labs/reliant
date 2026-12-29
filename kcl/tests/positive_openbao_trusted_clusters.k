"""
Positive test — OpenBao.trusted_clusters: a second and third cluster read the
store. Each gets a mount of its own with its issuer (discovery or declared
keys), and one binding per namespace holding exactly the names delivered to it.
A source on a trusted cluster is not warned about.
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}
_edge = forge.ClusterTarget {cluster = "gke_edge", namespace = "edge", platform = "amd64", connected_cluster = "edge"}
_lab = forge.ClusterTarget {cluster = "k3d-lab", namespace = "lab", platform = "amd64", connected_cluster = "lab"}

_src = lambda secret: str, stored: str, where: str -> forge.ExternalSecret {
    forge.ExternalSecret {
        name = secret
        namespace = "app"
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
    gateways = [forge.Gateway {
        name = "public"
        listeners = [forge.GatewayListener {name = "https", port = 443, protocol = "HTTPS", hostname = "secrets.example.com", tls = forge.GatewayTLS {cert_issuer = "letsencrypt", secret_name = "secrets-tls"}}]
    }]
    openbao = forge.OpenBao {
        public = forge.OpenBaoPublic {host = "secrets.example.com", gateway = "public"}
        trusted_clusters = [
            forge.OpenBaoTrustedCluster {
                cluster = _edge
                issuer = forge.OpenBaoIssuerDiscovery {url = "https://container.googleapis.com/v1/projects/acme/locations/us-central1/clusters/edge"}
            }
            forge.OpenBaoTrustedCluster {
                cluster = _lab
                issuer = forge.OpenBaoIssuerKeys {
                    issuer = "https://kubernetes.default.svc.cluster.local"
                    jwks = "{\"keys\": [{\"kty\": \"RSA\", \"use\": \"sig\", \"n\": \"sample\", \"e\": \"AQAB\"}]}"
                }
            }
        ]
    }
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}, forge.ExternalSecretsOperator {cluster = _edge}, forge.ExternalSecretsOperator {cluster = _lab}]
    required_secrets = [
        _src("on-hub", "HUB_NAME", "gke_hub")
        _src("on-edge", "EDGE_NAME", "gke_edge")
        _src("on-lab", "LAB_NAME", "k3d-lab")
    ]
})

_spec = [m for m in _out.manifests if m.kind == "OpenBao"][0].spec
_bindings = _spec.access.bindings
_clusters = _spec.access.clusters
_edge_ss = [x for x in _out.manifests if x.kind == "SecretStore" and x.metadata.labels["forge.dev/cluster"] == "gke_edge"][0]

assert_three_mounts = [c.id for c in _clusters] == ["hub", "edge", "lab"]
assert_audiences = [c.audience for c in _clusters] == ["https://secrets.example.com/c/hub", "https://secrets.example.com/c/edge", "https://secrets.example.com/c/lab"]
assert_discovery = _clusters[1].oidcDiscoveryURL == _clusters[1].boundIssuer and "jwks" not in _clusters[1]
assert_keys = _clusters[2].boundIssuer == "https://kubernetes.default.svc.cluster.local" and "oidcDiscoveryURL" not in _clusters[2]
assert_each_reads_its_own = {b.cluster: b.names for b in _bindings} == {"hub" = ["HUB_NAME"], "edge" = ["EDGE_NAME"], "lab" = ["LAB_NAME"]}
assert_the_secretstore_logs_in_on_that_mount = _edge_ss.spec.provider.vault.auth.jwt.path == "jwt-edge" and _edge_ss.spec.provider.vault.auth.jwt.kubernetesServiceAccountToken.audiences == ["https://secrets.example.com/c/edge"]
assert_no_warning = len([w for w in _out.openbao.warnings if "does not trust it" in w]) == 0
