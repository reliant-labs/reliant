"""An empty KubernetesInventory node label key is refused."""
# expect: KubernetesInventory.node_labels has an empty label key
import forge

_inventory = forge.KubernetesInventory {node_labels = [""]}
