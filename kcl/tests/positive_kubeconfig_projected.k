"""
KubeconfigSecret {credential = "projected"}: a kubeconfig for a reader in the
same cluster, with no Secret anywhere. forge renders a ConfigMap kubeconfig
whose credential is the reading pod's own token, and binds the declared rules
to that pod's ServiceAccount.

Exercises:
  * The ConfigMap: relative tokenFile and certificate-authority, in-cluster
    server, the declared context name.
  * A ClusterRole for a cluster-wide declaration, Roles for a namespaced one.
  * Two readers share one ConfigMap and one binding with both subjects; a
    reader's own `serviceAccount` override is the subject.
  * A single reader's objects are its own (`--target` ships them).
  * Nothing is left for forge to mint, and no Secret is rendered.
"""

import forge
import forge.workloads as fw
import json
import forge.lib.projected_kubeconfig as pkc

_cp = forge.Cluster {name = "cp"}
_target = forge.ClusterTarget {cluster = "k3d-cp", namespace = "dev"}

_hub = forge.KubeconfigSecret {
    name = "hub-kubeconfig"
    in_cluster = "k3d-cp"
    target_cluster = "cp"
    context_name = "hub"
    reachability = "in-cluster"
    credential = "projected"
    service_account = forge.KubeconfigServiceAccount {
        rules = [
            forge.KubeconfigPolicyRule {resources = ["namespaces"], verbs = ["get"]}
            forge.KubeconfigPolicyRule {api_groups = ["rbac.authorization.k8s.io"], resources = ["clusterroles"], verbs = ["bind"], resource_names = ["hub-source"]}
        ]
    }
}

_reader = forge.KubeconfigSecret {
    name = "reader-kubeconfig"
    in_cluster = "k3d-cp"
    target_cluster = "cp"
    context_name = "reader"
    reachability = "in-cluster"
    credential = "projected"
    service_account = forge.KubeconfigServiceAccount {
        namespaces = ["app-a", "app-b"]
        rules = [forge.KubeconfigPolicyRule {resources = ["pods"], verbs = ["list"]}]
    }
}

_workload = lambda name: str, configs: [str], account: str -> any {
    forge.Workload {
        name = name
        kind = "service"
        image = "registry.example.com/app:v1"
        if account:
            serviceAccount = account
        volumes = [fw.Volume {name = c, mountPath = "/etc/${c}", readOnly = True, source = fw.VolumeSource {kubeconfig = fw.KubeconfigVolumeSource {configMap = c}}} for c in configs]
        runtime = forge.OnCluster {target = _target}
    }
}

_bundle = forge.Bundle {
    project = "fixture"
    cluster_target = _target
    clusters = [_cp]
    kubeconfig_secrets = [_hub, _reader]
    workloads = [
        _workload("converger", ["hub-kubeconfig", "reader-kubeconfig"], "")
        _workload("proxy", ["hub-kubeconfig"], "proxy-identity")
    ]
}

output = forge.render(_bundle)
_manifests = forge.render(_bundle).manifests
_named = lambda kind: str, name: str -> [any] {
    [m for m in _manifests if m.kind == kind and m.metadata.name == name]
}

assert_nothing_to_mint = output.kubeconfig_secrets == []
assert_no_secret = len([m for m in _manifests if m.kind == "Secret"]) == 0

_cm = _named("ConfigMap", "hub-kubeconfig")
assert_one_config_map = len(_cm) == 1 and _cm[0].metadata.namespace == "dev"
_kc = json.decode(_cm[0].data["kubeconfig"])
assert_server = _kc.clusters[0].cluster == {server = "https://kubernetes.default.svc", "certificate-authority" = "ca.crt"}
assert_credential_is_a_file = _kc.users[0].user == {tokenFile = "token"}
assert_context = _kc["current-context"] == "hub" and _kc.contexts[0].context.namespace == "dev"

_hub_rbac = pkc.rbac_name("dev", "hub-kubeconfig")
_reader_rbac = pkc.rbac_name("dev", "reader-kubeconfig")
_role = _named("ClusterRole", _hub_rbac)
assert_rules = len(_role) == 1 and _role[0].rules == [
    {apiGroups = [""], resources = ["namespaces"], verbs = ["get"]}
    {apiGroups = ["rbac.authorization.k8s.io"], resources = ["clusterroles"], verbs = ["bind"], resourceNames = ["hub-source"]}
]
_binding = _named("ClusterRoleBinding", _hub_rbac)[0]
assert_both_readers = [s.name for s in _binding.subjects] == ["converger", "proxy-identity"]
assert_reader_namespace = all s in _binding.subjects {s.namespace == "dev"}
assert_cluster_label = _binding.metadata.labels["forge.dev/cluster"] == "k3d-cp"
# Shared by two workloads, so neither owns it.
assert_shared_unowned = "app.kubernetes.io/name" not in _binding.metadata.labels

_roles = _named("Role", _reader_rbac)
assert_namespaced = sorted([r.metadata.namespace for r in _roles]) == ["app-a", "app-b"]
assert_namespaced_bindings = len(_named("RoleBinding", _reader_rbac)) == 2
assert_no_cluster_role_when_namespaced = len(_named("ClusterRole", _reader_rbac)) == 0
assert_sole_reader_owns = _named("ConfigMap", "reader-kubeconfig")[0].metadata.labels["app.kubernetes.io/name"] == "converger"
