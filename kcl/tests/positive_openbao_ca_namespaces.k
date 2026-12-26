"""
Positive test — OpenBao.ca_namespaces: the converge Job also publishes the
store's CA into namespaces no SecretStore binds (a client whose role an app
writes at runtime), beside the binding namespaces, each once, and they are NOT
admitted to the API by that alone (ingressNamespaces is unchanged).
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}

_bundle = forge.Bundle {
    project = "acme"
    cluster_target = _hub
    openbao = forge.OpenBao {
        storage = forge.OpenBaoPostgres {
            cloudsql_instance = "acme:us-central1:pg"
            gcp_service_account = "openbao@acme.iam.gserviceaccount.com"
            password = forge.BootstrapSecret {name = "openbao-pg-password-prod"}
        }
        listeners = [
            forge.OpenBaoListener {port = 8200}
            forge.OpenBaoListener {port = 8300, tls = False, transitional_reason = "clients move to https by 2026-12-01"}
        ]
        ca_namespaces = ["observability-data", "payments"]
        consumers = [
            forge.OpenBaoConsumer {
                name = "control-plane-service"
                workload = "admin-server"
                namespace = "acme-prod"
                grants = [forge.OpenBaoGrant {path = "secret/data/*", capabilities = ["create", "update"]}]
            }
            forge.OpenBaoConsumer {
                name = "deployer"
                workload = "deployer"
                namespace = "acme-prod"
                grants = [forge.OpenBaoGrant {
                    path = "secret/data/tenants/*"
                    capabilities = ["read"]
                    wildcard_read_reason = "until per-env grants land"
                }]
            }
        ]
    }
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}]
    required_secrets = [
        forge.ExternalSecret {
            name = "stripe"
            namespace = "payments"
            keys = ["key"]
            reason = "stripe"
            source = forge.StoreSource {
                store = forge.OpenBaoStore {}
                data = {"key" = "STRIPE_KEY"}
            }
        }
        forge.ExternalSecret {
            name = "other"
            namespace = "payments"
            keys = ["token", "dsn"]
            reason = "x"
            source = forge.StoreSource {
                store = forge.OpenBaoStore {}
                data = {"token" = "TOKEN"}
                templates = {"dsn" = "u:{{ .token }}"}
            }
        }
    ]
}

output = forge.render(_bundle)

_ob = [m for m in output.manifests if m.kind == "OpenBao"]
assert_ca_namespaces = _ob[0].spec.caNamespaces == ["observability-data", "payments"]
assert_ingress_unchanged = _ob[0].spec.ingressNamespaces == ["external-secrets", "payments"]
