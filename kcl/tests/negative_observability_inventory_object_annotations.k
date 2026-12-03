"""An annotation path is refused."""
# expect: goes through 'annotations'
import forge

_o = forge.InventoryObject {group = "batch", resource = "jobs", fields = ["metadata.annotations.owner"]}
