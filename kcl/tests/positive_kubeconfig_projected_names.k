"""
Two readers whose namespace and ConfigMap names join to the same text
(`a-b` + `c`, `a` + `b-c`) get RBAC objects of their own on a shared cluster:
sharing a name, each would carry the other's rules or subjects.
"""

import forge
import forge.workloads as fw
import forge.lib.projected_kubeconfig as pkc

_rendered = lambda ns: str, config: str, resource: str -> [any] {
    _target = forge.ClusterTarget {cluster = "k3d-cp", namespace = ns}
    forge.render(forge.Bundle {
        project = "fixture"
        cluster_target = _target
        clusters = [forge.Cluster {name = "cp"}]
        kubeconfig_secrets = [forge.KubeconfigSecret {
            name = config
            in_cluster = "k3d-cp"
            target_cluster = "cp"
            context_name = "hub"
            reachability = "in-cluster"
            credential = "projected"
            service_account = forge.KubeconfigServiceAccount {
                rules = [forge.KubeconfigPolicyRule {resources = [resource], verbs = ["get"]}]
            }
        }]
        workloads = [forge.Workload {
            name = "reader"
            kind = "service"
            image = "registry.example.com/app:v1"
            volumes = [fw.Volume {name = config, mountPath = "/etc/hub", readOnly = True, source = fw.VolumeSource {kubeconfig = fw.KubeconfigVolumeSource {configMap = config}}}]
            runtime = forge.OnCluster {target = _target}
        }]
    }).manifests
}

_one = _rendered("a-b", "c", "pods")
_two = _rendered("a", "b-c", "nodes")
_only = lambda ms: [any], kind: str -> any {
    [m for m in ms if m.kind == kind and m.metadata.name.startswith("forge-kubeconfig-")][0]
}

assert_roles_distinct = _only(_one, "ClusterRole").metadata.name != _only(_two, "ClusterRole").metadata.name
assert_bindings_distinct = _only(_one, "ClusterRoleBinding").metadata.name != _only(_two, "ClusterRoleBinding").metadata.name
_binds_its_own = lambda ms: [any], ns: str, resource: str -> bool {
    _role = _only(ms, "ClusterRole")
    _binding = _only(ms, "ClusterRoleBinding")
    _binding.roleRef.name == _role.metadata.name and [s.namespace for s in _binding.subjects] == [ns] and _role.rules[0].resources == [resource]
}
assert_each_binds_its_own = _binds_its_own(_one, "a-b", "pods") and _binds_its_own(_two, "a", "nodes")

# Bounded, and still distinct, when the readable part is cut.
_long = "x" * 253
_long_names = [pkc.rbac_name("n" * 63, _long), pkc.rbac_name("n" * 63, _long[:252] + "y")]
assert_long_names = _long_names[0] != _long_names[1] and all n in _long_names {len(n) <= 253}
