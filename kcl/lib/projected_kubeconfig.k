"""
The objects behind `forge.KubeconfigSecret {credential = "projected"}`: a
ConfigMap holding a kubeconfig whose credential is the reading pod's own
ServiceAccount token, and the declared rules bound to that ServiceAccount.

The kubeconfig names `token` and `ca.crt` by relative path. A workload mounts
it with a `source.kubeconfig` volume, which puts all three files in one
directory (pkg/deploy/v1alpha1.KubeconfigVolumeSource). Nothing here is a
Secret, so neither the deploy nor the reader needs to read one.
"""
import crypto
import json

# The kubeconfig, as JSON (which every kubeconfig loader reads as YAML).
kubeconfig = lambda context_name: str, ns: str -> str {
    json.encode({
        apiVersion = "v1"
        kind = "Config"
        clusters = [{name = context_name, cluster = {server = "https://kubernetes.default.svc", "certificate-authority" = "ca.crt"}}]
        users = [{name = context_name, user = {tokenFile = "token"}}]
        contexts = [{name = context_name, context = {cluster = context_name, user = context_name, namespace = ns}}]
        "current-context" = context_name
    })
}

_rule = lambda r: any -> any {
    {
        apiGroups = r.api_groups or [""]
        resources = r.resources
        verbs = r.verbs
    } | ({resourceNames = r.resource_names} if r.resource_names else {})
}

# The name of the grant for ConfigMap `cm_name`'s readers in `reader_ns`. The
# digest is what makes it theirs alone: both names may hold hyphens, so joined
# by one, `a-b` + `c` and `a` + `b-c` would share a ClusterRole and binding, and
# each would carry the other's rules or subjects. A namespace holds no "/". The
# readable part is cut to keep the whole under 253 characters.
rbac_name = lambda reader_ns: str, cm_name: str -> str {
    "forge-kubeconfig-" + "${reader_ns}-${cm_name}"[:200] + "-" + crypto.sha256("${reader_ns}/${cm_name}")[:16]
}

# The ConfigMap for the readers in `namespace`, then the rules bound to their
# ServiceAccounts (`accounts`): a Role in each of `namespaces`, or a
# ClusterRole when the list is empty. The RBAC names (rbac_name) differ from a
# minted credential's, so switching an existing declaration to "projected"
# rewrites no object the mint created.
objects = lambda cm_name: str, key: str, context_name: str, reader_ns: str, rules: [any], namespaces: [str], accounts: [str] -> [any] {
    _rbac = rbac_name(reader_ns, cm_name)
    _rules = [_rule(r) for r in rules]
    _subjects = [{kind = "ServiceAccount", name = a, namespace = reader_ns} for a in accounts]
    _ref = lambda role_kind: str -> any {
        {apiGroup = "rbac.authorization.k8s.io", kind = role_kind, name = _rbac}
    }
    _grants = [item for ns in namespaces for item in [
        {apiVersion = "rbac.authorization.k8s.io/v1", kind = "Role", metadata = {name = _rbac, namespace = ns}, rules = _rules}
        {apiVersion = "rbac.authorization.k8s.io/v1", kind = "RoleBinding", metadata = {name = _rbac, namespace = ns}, roleRef = _ref("Role"), subjects = _subjects}
    ]] if namespaces else [
        {apiVersion = "rbac.authorization.k8s.io/v1", kind = "ClusterRole", metadata = {name = _rbac}, rules = _rules}
        {apiVersion = "rbac.authorization.k8s.io/v1", kind = "ClusterRoleBinding", metadata = {name = _rbac}, roleRef = _ref("ClusterRole"), subjects = _subjects}
    ]
    [{apiVersion = "v1", kind = "ConfigMap", metadata = {name = cm_name, namespace = reader_ns}, data = {"${key}" = kubeconfig(context_name, reader_ns)}}] + _grants
}
