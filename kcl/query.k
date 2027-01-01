# The forge query component's lowering (schema.k QueryComponent; DataAccess
# .component): the ExternalSecrets of the databases' stored credentials, and,
# when an env opts in, the component that runs `forge db query`: its
# ServiceAccount, configuration, Deployment, Service, NetworkPolicy and the
# access rules. cmd/forge-query reads the configuration (internal/forgequery,
# "forge.query.config/v1"); pkg/queryapi names the group, verbs and port.

import crypto
import json
import .lib.labels as labels_lib
import .lib.eso as eso_lib

_QUERY_NAME: str = "forge-query"
_QUERY_PORT: int = 8443
_QUERY_GROUP: str = "query.forge.dev"
_QUERY_RESOURCE: str = "environments"
_QUERY_CONFIG_SCHEMA: str = "forge.query.config/v1"
_QUERY_CONFIG_DIR: str = "/etc/forge-query"
_QUERY_DB_DIR: str = "/var/run/forge-query/db"
# What a member may reach: the component through the API server's proxy, by
# this one name. `services/proxy` can be pinned; `pods/portforward` cannot.
_QUERY_PROXY_NAME: str = "https:forge-query:8443"

# --- Stored credentials ------------------------------------------------------

_database_credential_name = lambda name: str -> str {
    name + "-db-credential"
}

# The Secret an ExternalDatabase's password is read from.
_database_password_secret = lambda x: any -> str {
    _database_credential_name(x.name) if x.credential else x.password_secret
}

# One ExternalSecret per ExternalDatabase that names its password in a store,
# rendered like a declared required_secrets entry.
_database_credential_secrets = lambda b: any -> [any] {
    [ExternalSecret {
        name = _database_credential_name(x.name)
        namespace = _external_database_placement(b, x).namespace
        keys = ["password"]
        reason = "password of role ${x.username} on external database ${x.name} (forge db query)"
        source = StoreSource {
            store = x.credential.store
            data = {"password" = x.credential.password}
            pin = {"${x.credential.password}" = x.credential.pin} if x.credential.pin else {}
            refresh = x.credential.refresh
            cluster = _external_database_placement(b, x).cluster
        }
    } for x in b.external_databases if x.credential] + _managed_database_secrets(b)
}

_external_database_placement = lambda b: any, x: any -> any {
    _target = x.runtime.target if x.runtime else _primary_target(b)
    assert _target, "ExternalDatabase '${x.name}' declares a credential but no cluster to sync it to: bind `runtime = forge.OnCluster {target = ...}` on it"
    {cluster = _target.cluster, namespace = x.namespace or _target.namespace}
}

# --- The read-only role's Secret ----------------------------------------------
#
# CloudNativePG gives forge_ro the password in <database>-forge-ro but does not
# create that Secret. Unless the env declares it (from a store, or rendered), a
# Job creates it: `forge-query ensure-reader`, under an identity that may only
# create Secrets, pinned by an admission policy to those names and that type.

_QUERY_ENSURE_NAME: str = "forge-query-ensure-reader"

_query_declares_secret = lambda b: any, namespace: str, name: str -> bool {
    True if len([s for s in b.required_secrets if s.name == name and s.namespace == namespace]) > 0 or len([s for s in b.rendered_secrets if s.name == name and (s.namespace or (b.cluster_target.namespace if b.cluster_target else "")) == namespace]) > 0 else False
}

# The ManagedDatabases the Job creates the Secret for, by name.
_query_ensure_databases = lambda b: any -> [str] {
    [d.name for d in _query_databases(b) if d.password.secret == d.name + "-forge-ro" and not _query_declares_secret(b, d.namespace, d.password.secret) and len([m for m in b.databases if m.name == d.name]) > 0]
}

_query_ensure_objects = lambda b: any, ns: str, labels: {str:str}, image: str -> [any] {
    _dbs = _query_ensure_databases(b)
    _env = labels_lib.env_value(b.env)
    _named = labels | {"app.kubernetes.io/name" = _QUERY_ENSURE_NAME, "forge.dev/component" = _QUERY_ENSURE_NAME}
    _meta = {name = _QUERY_ENSURE_NAME, namespace = ns, labels = _named}
    _guard = "${_QUERY_ENSURE_NAME}-${ns}"
    _names = ", ".join(["'${d}-forge-ro'" for d in _dbs])
    _template = {
        metadata = {labels = _named | {"forge.dev/job-name" = _QUERY_ENSURE_NAME}}
        spec = {
            serviceAccountName = _QUERY_ENSURE_NAME
            restartPolicy = "OnFailure"
            securityContext = {runAsNonRoot = True, runAsUser = 65532, runAsGroup = 65532, seccompProfile.type = "RuntimeDefault"}
            containers = [{
                name = "ensure-reader"
                image = image
                args = ["ensure-reader", "--namespace", ns, "--env", _env, "--part-of", b.project] + _dbs
                resources = {requests = {cpu = "10m", memory = "32Mi"}, limits = {memory = "128Mi"}}
                securityContext = {readOnlyRootFilesystem = True, allowPrivilegeEscalation = False, capabilities.drop = ["ALL"]}
            }]
        }
    }
    _objects = [
        {apiVersion = "v1", kind = "ServiceAccount", metadata = _meta}
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "Role"
            metadata = _meta
            rules = [{apiGroups = [""], resources = ["secrets"], verbs = ["create"]}]
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "RoleBinding"
            metadata = _meta
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "Role", name = _QUERY_ENSURE_NAME}
            subjects = [{kind = "ServiceAccount", name = _QUERY_ENSURE_NAME, namespace = ns}]
        }
        # A Role cannot limit what `create` creates; this does. Cluster-scoped.
        {
            apiVersion = "admissionregistration.k8s.io/v1"
            kind = "ValidatingAdmissionPolicy"
            metadata = {name = _guard, labels = _named}
            spec = {
                failurePolicy = "Fail"
                matchConstraints.resourceRules = [{apiGroups = [""], apiVersions = ["v1"], resources = ["secrets"], operations = ["CREATE", "UPDATE", "DELETE"]}]
                matchConditions = [{name = "only-ensure-reader", expression = "request.userInfo.username == 'system:serviceaccount:${ns}:${_QUERY_ENSURE_NAME}'"}]
                validations = [
                    {
                        expression = "request.operation == 'CREATE' && request.namespace == '${ns}' && request.name in [${_names}]"
                        message = "${_QUERY_ENSURE_NAME} may only create the read-only role Secrets of ${ns}: ${_names}"
                        reason = "Forbidden"
                    }
                    {
                        expression = "request.operation == 'DELETE' || object.type == 'kubernetes.io/basic-auth'"
                        message = "a read-only role Secret is kubernetes.io/basic-auth: another type could mint a ServiceAccount token"
                        reason = "Forbidden"
                    }
                ]
            }
        }
        {
            apiVersion = "admissionregistration.k8s.io/v1"
            kind = "ValidatingAdmissionPolicyBinding"
            metadata = {name = _guard, labels = _named}
            spec = {policyName = _guard, validationActions = ["Deny", "Audit"]}
        }
        # Named by the hash of its spec (a Job's template is immutable), after
        # the rollout, so a problem with it never holds up the release.
        {
            apiVersion = "batch/v1"
            kind = "Job"
            metadata = {
                name = "${_QUERY_ENSURE_NAME}-${crypto.sha256(json.encode(_template))[:8]}"
                namespace = ns
                labels = _named | {"forge.dev/job-name" = _QUERY_ENSURE_NAME}
                annotations = {"forge.dev/deploy-phase" = "post-rollout"}
            }
            spec = {backoffLimit = 6, activeDeadlineSeconds = 600, template = _template}
        }
    ]
    _egress = [{
        apiVersion = "networking.k8s.io/v1"
        kind = "NetworkPolicy"
        metadata = _meta
        spec = {
            podSelector.matchLabels = {"app.kubernetes.io/name" = _QUERY_ENSURE_NAME}
            policyTypes = ["Egress"]
            egress = [{ports = [{protocol = "TCP", port = 443}, {protocol = "TCP", port = 6443}]}]
        }
    }] if b.network_policy else []
    (_objects + _egress) if _dbs else []
}

# --- The component ------------------------------------------------------------

_query_component = lambda b: any -> any {
    b.data_access.component if b.data_access and b.data_access.component else None
}

# The databases the component serves, as its configuration names them, each
# with where it runs and the files it mounts.
_query_databases = lambda b: any -> [any] {
    [_query_managed_database(b, d) for d in b.databases if _render_database(d, b).runtime == "cluster" and _render_database(d, b).cluster] \
        + [_query_external_database(b, x) for x in b.external_databases]
}

# A ManagedDatabase: CloudNativePG's read Service (the primary's when there is
# no replica), its read-only role, that role's Secret and the cluster CA, whose
# certificate carries the Service names.
_query_managed_database = lambda b: any, d: any -> any {
    _r = _render_database(d, b)
    _replica = (d.spec.instances or 1) > 1
    _service = d.name + ("-ro" if _replica else "-rw")
    # A restored database keeps its source's names (pkg/deploy
    # ManagedDatabaseIdentifiers).
    _source = d.spec.restore.sourceDatabase if d.spec.restore and d.spec.restore.sourceDatabase else d.name
    {
        name = d.name
        cluster = _r.cluster
        namespace = _r.namespace
        host = "${_service}.${_r.namespace}.svc"
        port = 5432
        database = _source.replace("-", "_")
        username = "forge_ro"
        sslmode = "verify-full"
        tls_server_name = ""
        replica = "ro" if _replica else "rw"
        password = {secret = d.name + "-forge-ro", key = "password"}
        ca = {secret = d.name + "-ca", key = "ca.crt"}
    }
}

_query_external_database = lambda b: any, x: any -> any {
    _target = x.runtime.target if x.runtime else _primary_target(b)
    assert _target, "ExternalDatabase '${x.name}' has no cluster: bind `runtime = forge.OnCluster {target = ...}` on it, so data_access.component knows where to run"
    _namespace = x.namespace or _target.namespace
    {
        name = x.name
        cluster = _target.cluster
        namespace = _namespace
        host = x.host or "${x.service}.${_namespace}.svc"
        port = x.port or 5432
        database = x.database
        username = x.username
        sslmode = x.sslmode
        tls_server_name = x.tls_server_name
        replica = ""
        password = {secret = _database_password_secret(x), key = x.password_key}
        ca = ({secret = x.ca_secret, key = x.ca_key} if x.ca_secret else {configmap = x.ca_configmap, key = x.ca_key}) if x.sslmode == "verify-full" else None
    }
}

# Where the component runs: the one cluster and namespace its databases share.
_query_placement = lambda b: any -> any {
    _dbs = _query_databases(b)
    assert _dbs, "data_access.component: ${b.env or 'this env'} has no database on a cluster to serve (a hosted database is served by the control plane). Drop component"
    _places = sorted({"${d.cluster}/${d.namespace}": 0 for d in _dbs})
    assert len(_places) == 1, "data_access.component runs in one namespace, the one its credentials are in (a pod mounts Secrets from its own), but the env's databases are in ${_places}: put them in one namespace"
    {cluster = _dbs[0].cluster, namespace = _dbs[0].namespace}
}

_render_data_access_with_component = lambda b: any -> any {
    _policy = _render_data_access(b.data_access, b.lifecycle or "")
    _base = _policy if _policy else {"db_query": _data_access_db_query(b.data_access, b.lifecycle or "")}
    (_base | {
        "component": {
            "cluster": _query_placement(b).cluster
            "namespace": _query_placement(b).namespace
            "service": _QUERY_NAME
        }
    }) if _query_component(b) else _policy
}

_render_query_members = lambda b: any -> any {
    {"members": {m: _query_subject(s) for m, s in _query_component(b).members}}
}

_query_subject = lambda s: any -> {str:str} {
    {"kind": s.kind, "name": s.name} | ({"namespace": s.namespace} if s.namespace else {})
}

_query_binding_subject = lambda s: any -> {str:str} {
    {kind = s.kind, name = s.name, namespace = s.namespace} if s.kind == "ServiceAccount" else {kind = s.kind, name = s.name, apiGroup = "rbac.authorization.k8s.io"}
}

_query_config = lambda b: any -> str {
    json.encode({
        "schema": _QUERY_CONFIG_SCHEMA
        "project": b.project
        "env": labels_lib.env_value(b.env)
        "policy": _data_access_db_query(b.data_access, b.lifecycle or "")
        "members": {m: _query_subject(s) for m, s in _query_component(b).members}
        "databases": [{
            "name": d.name
            "host": d.host
            "port": d.port
            "database": d.database
            "username": d.username
            "password_file": "${_QUERY_DB_DIR}/${d.name}/password"
            "sslmode": d.sslmode
            if d.ca:
                "ca_file": "${_QUERY_DB_DIR}/${d.name}/ca.crt"
            if d.tls_server_name:
                "tls_server_name": d.tls_server_name
            if d.replica:
                "replica": d.replica
        } for d in _query_databases(b)]
    })
}

# One volume per database: its password and, for verify-full, its CA, and no
# other key of either Secret. Optional, so one database whose credential does
# not exist yet is refused by name instead of keeping the component from
# starting.
_query_volume = lambda d: any -> any {
    _password = {secret = {name = d.password.secret, optional = True, items = [{key = d.password.key, path = "password"}]}}
    _ca = [({secret = {name = d.ca.secret, optional = True, items = [{key = d.ca.key, path = "ca.crt"}]}} if d.ca.secret else {configMap = {name = d.ca.configmap, optional = True, items = [{key = d.ca.key, path = "ca.crt"}]}})] if d.ca else []
    [_password] + _ca
}

_query_component_objects = lambda b: Bundle -> [any] {
    _c = _query_component(b)
    _env = labels_lib.env_value(b.env)
    assert b.project and _env, "data_access.component needs Bundle.project and an env: a caller's token is minted for forge-query:<project>/<env>"
    _image = _c.image or FORGE_QUERY_IMAGE
    assert _image, "data_access.component: this forge release pins no forge-query image yet. Set image = \"<registry>/forge-query@sha256:...\" on the forge.QueryComponent"
    _place = _query_placement(b)
    _ns = _place.namespace
    _labels = {
        "app.kubernetes.io/name" = _QUERY_NAME
        "app.kubernetes.io/managed-by" = "forge"
        "app.kubernetes.io/part-of" = b.project
        "forge.dev/component-owner" = eso_lib.eso_owner(b.project, _env)
        "forge.dev/component" = _QUERY_NAME
        "forge.dev/cluster" = _place.cluster
    }
    _meta = lambda name: str -> any {
        {name = name, namespace = _ns, labels = _labels}
    }
    _config = _query_config(b)
    _dbs = _query_databases(b)
    _access = lambda name: str, verbs: [str], subjects: [any] -> [any] {
        [
            {
                apiVersion = "rbac.authorization.k8s.io/v1"
                kind = "Role"
                metadata = _meta(name)
                rules = [{apiGroups = [_QUERY_GROUP], resources = [_QUERY_RESOURCE], resourceNames = [_env], verbs = verbs}]
            }
            {
                apiVersion = "rbac.authorization.k8s.io/v1"
                kind = "RoleBinding"
                metadata = _meta(name)
                roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "Role", name = name}
                subjects = subjects
            }
        ]
    }
    _bound = lambda name: str, rules: [any], subject: any -> [any] {
        [
            {apiVersion = "rbac.authorization.k8s.io/v1", kind = "Role", metadata = _meta(name), rules = rules}
            {
                apiVersion = "rbac.authorization.k8s.io/v1"
                kind = "RoleBinding"
                metadata = _meta(name)
                roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "Role", name = name}
                subjects = [subject]
            }
        ]
    }
    _proxy_rule = {apiGroups = [""], resources = ["services/proxy"], resourceNames = [_QUERY_PROXY_NAME], verbs = ["create", "get"]}
    _member_accounts = [{kind = "ServiceAccount", name = "dbquery-" + m, namespace = _ns} for m, _ in _c.members]
    [
        {apiVersion = "v1", kind = "ServiceAccount", metadata = _meta(_QUERY_NAME)}
        {apiVersion = "v1", kind = "ConfigMap", metadata = _meta(_QUERY_NAME), data = {"config.json" = _config}}
        {
            apiVersion = "apps/v1"
            kind = "Deployment"
            metadata = _meta(_QUERY_NAME)
            spec = {
                replicas = _c.replicas
                selector.matchLabels = {"app.kubernetes.io/name" = _QUERY_NAME}
                template = {
                    metadata = {
                        labels = _labels
                        # A configuration change rolls the Deployment.
                        annotations = {"forge.dev/query-config-sha256" = crypto.sha256(_config)}
                    }
                    spec = {
                        serviceAccountName = _QUERY_NAME
                        securityContext = {runAsNonRoot = True, runAsUser = 65532, runAsGroup = 65532, seccompProfile.type = "RuntimeDefault"}
                        containers = [{
                            name = _QUERY_NAME
                            image = _image
                            args = ["serve"]
                            env = [{name = "POD_NAMESPACE", valueFrom.fieldRef.fieldPath = "metadata.namespace"}]
                            ports = [{name = "https", containerPort = _QUERY_PORT}]
                            livenessProbe = {httpGet = {path = "/healthz", port = "https", scheme = "HTTPS"}, periodSeconds = 20}
                            readinessProbe = {httpGet = {path = "/healthz", port = "https", scheme = "HTTPS"}, periodSeconds = 10}
                            resources = _c.resources
                            securityContext = {readOnlyRootFilesystem = True, allowPrivilegeEscalation = False, capabilities.drop = ["ALL"]}
                            volumeMounts = [{name = "config", mountPath = _QUERY_CONFIG_DIR, readOnly = True}] \
                                + [{name = "db-${i}", mountPath = "${_QUERY_DB_DIR}/${d.name}", readOnly = True} for i, d in _dbs]
                        }]
                        volumes = [{name = "config", configMap.name = _QUERY_NAME}] \
                            + [{name = "db-${i}", projected.sources = _query_volume(d)} for i, d in _dbs]
                    }
                }
            }
        }
        {
            apiVersion = "v1"
            kind = "Service"
            metadata = _meta(_QUERY_NAME)
            spec = {
                selector = {"app.kubernetes.io/name" = _QUERY_NAME}
                ports = [{name = "https", port = _QUERY_PORT, targetPort = "https"}]
            }
        }
        {
            apiVersion = "networking.k8s.io/v1"
            kind = "NetworkPolicy"
            metadata = _meta(_QUERY_NAME)
            spec = {
                podSelector.matchLabels = {"app.kubernetes.io/name" = _QUERY_NAME}
                # The API server's proxy reaches the pod from an address that
                # varies by provider, so the token, not this policy, is the
                # gate. Egress is named only where the env denies it by
                # default; DNS is already allowed there.
                policyTypes = ["Ingress"] + (["Egress"] if b.network_policy else [])
                ingress = [{ports = [{protocol = "TCP", port = _QUERY_PORT}]}]
                if b.network_policy:
                    egress = [{ports = [{protocol = "TCP", port = p} for p in sorted({p: 0 for p in [d.port for d in _dbs] + [443, 6443]})]}]
            }
        }
        # TokenReview and SubjectAccessReview, the built-in role that grants
        # exactly those two creates. Cluster-scoped: whoever first applies it
        # needs cluster-admin rights.
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "ClusterRoleBinding"
            metadata = {name = "${_QUERY_NAME}-${_ns}", labels = _labels}
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "ClusterRole", name = "system:auth-delegator"}
            subjects = [{kind = "ServiceAccount", name = _QUERY_NAME, namespace = _ns}]
        }
    ] \
        + [{apiVersion = "v1", kind = "ServiceAccount", metadata = _meta("dbquery-" + m), automountServiceAccountToken = False} for m, _ in _c.members] \
        + (_access("${_QUERY_NAME}-members", ["dbquery"], _member_accounts) if _c.members else []) \
        + (_access("${_QUERY_NAME}-delegates", ["dbquery", "dbquery-onbehalf"], [_query_binding_subject(s) for s in _c.delegates]) if _c.delegates else []) \
        + sum([_bound("dbquery-" + m, [
            {apiGroups = [""], resources = ["serviceaccounts/token"], resourceNames = ["dbquery-" + m], verbs = ["create"]}
            _proxy_rule
        ], _query_binding_subject(s)) for m, s in _c.members], []) \
        + sum([_bound("${_QUERY_NAME}-delegate-proxy-${i}", [_proxy_rule], _query_binding_subject(s)) for i, s in _c.delegates], []) \
        + _query_ensure_objects(b, _ns, _labels, _image)
}
