# expect: KubeconfigServiceAccount.name is required
import forge

_minted = forge.KubeconfigSecret {
    name = "hub-kubeconfig"
    in_cluster = "k3d-cp"
    target_cluster = "cp"
    context_name = "hub"
    reachability = "in-cluster"
    service_account = forge.KubeconfigServiceAccount {
        namespace = "dev"
        rules = [forge.KubeconfigPolicyRule {resources = ["pods"], verbs = ["list"]}]
    }
}
