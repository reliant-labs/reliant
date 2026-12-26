"""An InventoryObject without a resource is refused."""
# expect: InventoryObject.resource is required
import forge

_o = forge.InventoryObject {group = "batch", resource = ""}
