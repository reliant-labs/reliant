# expect: binds its rules to the ServiceAccount of each cluster workload that mounts it, and none does
# expect: forge.ExternalSecret with a source
import forge

_projected = forge.KubeconfigSecret {
    name = "evidence-kubeconfig"
    in_cluster = "k3d-cp"
    target_cluster = "cp"
    context_name = "evidence"
    reachability = "in-cluster"
    credential = "projected"
    service_account = forge.KubeconfigServiceAccount {
        rules = [forge.KubeconfigPolicyRule {resources = ["pods"], verbs = ["list"]}]
    }
}

output = forge.render(forge.Bundle {project = "fixture", kubeconfig_secrets = [_projected], workloads = []})
