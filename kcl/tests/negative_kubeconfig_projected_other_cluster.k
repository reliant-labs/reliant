# expect: credential = 'projected' is the reading pod's own token
# expect: forge.ExternalSecret with a source
import forge

_projected = forge.KubeconfigSecret {
    name = "workload-kubeconfig"
    in_cluster = "k3d-cp"
    target_cluster = "workload"
    context_name = "workload"
    reachability = "in-cluster"
    credential = "projected"
    service_account = forge.KubeconfigServiceAccount {
        rules = [forge.KubeconfigPolicyRule {resources = ["pods"], verbs = ["list"]}]
    }
}
