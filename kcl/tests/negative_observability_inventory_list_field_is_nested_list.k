"""A list element's field naming a list declared inside it is refused."""
# expect: field 'resources' is a list, which never ships as a field
import forge

_x = forge.InventoryList {path = "status.flavorsUsage", fields = ["name", "resources"], lists = [forge.InventoryList {path = "resources", fields = ["name"]}]}
