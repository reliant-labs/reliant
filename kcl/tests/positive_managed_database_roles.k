"""
Positive test — ManagedDatabase.owner and .roles: the cluster record names the
role Secrets, and each stored password is one basic-auth ExternalSecret per
namespace that needs it, carrying the keys a forge.DatabaseRef reads.
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "shop", platform = "amd64", connected_cluster = "hub"}

_pw = lambda name: str -> forge.StoreCredential {
    forge.StoreCredential {store = forge.OpenBaoStore {}, password = name}
}

_out = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = _hub
    openbao = forge.OpenBao {}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}]
    databases = [
        forge.ManagedDatabase {
            name = "order-db"
            namespace = "data"
            owner = forge.DatabaseOwner {role = "orders", credential = _pw("ORDERS_DB_PASSWORD"), namespaces = ["shop", "data"]}
            roles = [
                forge.DatabaseRole {name = "readers"}
                forge.DatabaseRole {name = "report_user", member_of = ["readers"], credential = _pw("REPORT_DB_PASSWORD")}
            ]
        }
        forge.ManagedDatabase {name = "plain"}
    ]
})

_records = {m.metadata.name: m for m in _out.manifests if m.kind == "ManagedDatabase"}
_settings = _records["order-db"].clusterSettings
_es = [m for m in _out.manifests if m.kind == "ExternalSecret"]
_owner = [m for m in _es if m.metadata.name == "order-db-app"]
_role = [m for m in _es if m.metadata.name == "order-db-role-report-user"]
_data = [m for m in _owner if m.metadata.namespace == "data"][0]

assert_owner_record = _settings.owner == {role = "orders", credentialSecret = "order-db-app"}
assert_group_role_has_no_secret = "passwordSecret" not in _settings.roles[0]
assert_login_role_secret = _settings.roles[1].passwordSecret == "order-db-role-report-user"
assert_one_owner_secret_per_namespace = sorted([m.metadata.namespace for m in _owner]) == ["data", "shop"]
assert_role_secret_in_the_database_namespace = [m.metadata.namespace for m in _role] == ["data"]
assert_basic_auth = _data.spec.target.template.type == "kubernetes.io/basic-auth"
assert_reload = _data.spec.target.template.metadata.labels["cnpg.io/reload"] == "true"
assert_username = _data.spec.target.template.data.username == "orders"
assert_host = _data.spec.target.template.data.host == "order-db-rw.data"
assert_database = _data.spec.target.template.data.dbname == "order_db"
assert_listed_as_required = len([s for s in _out.required_secrets if s.name == "order-db-app"]) == 2
assert_none_undeclared = "clusterSettings" not in _records["plain"]
