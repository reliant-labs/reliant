"""k8s.resource.name is the plural alone: one entry per resource."""
# expect: declares a resource twice
import forge

_i = forge.KubernetesInventory {objects = [forge.InventoryObject {group = "batch", resource = "jobs"}, forge.InventoryObject {group = "other.io", resource = "jobs"}]}
