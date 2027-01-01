"""A field inside a declared list that nests lists is refused, naming how to
declare it: nested lists are new, so their mistakes never render."""
# expect: field 'status.flavorsUsage.name' lies inside list 'status.flavorsUsage'
import forge

_x = forge.InventoryObject {resource = "clusterqueues", fields = ["status.flavorsUsage.name"], lists = [forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], lists = [forge.InventoryList {path = "resources", fields = ["name"], max = 4}]}]}
