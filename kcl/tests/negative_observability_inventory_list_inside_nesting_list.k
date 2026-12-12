"""A list inside a declared list that nests lists is refused: it nests under
that list's lists."""
# expect: list 'status.flavorsUsage.resources' lies inside list 'status.flavorsUsage'
import forge

_x = forge.InventoryObject {resource = "clusterqueues", lists = [forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], lists = [forge.InventoryList {path = "x", fields = ["a"], max = 4}]}, forge.InventoryList {path = "status.flavorsUsage.resources", fields = ["name"]}]}
