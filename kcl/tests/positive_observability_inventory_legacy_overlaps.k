"""Legacy flat declarations keep accepting duplicate and overlapping paths."""
import forge

_x = forge.InventoryObject {
    resource = "jobs"
    fields = ["status.x", "status.x.name", "status.usage", "spec.template.spec.containers.image"]
    lists = [
        forge.InventoryList {path = "status.x", fields = ["a"], max = 1}
        forge.InventoryList {path = "status.x", fields = ["b"], max = 1}
        forge.InventoryList {path = "status.x.items", fields = ["name"], max = 1}
        forge.InventoryList {path = "status.usage.flavors", fields = ["name"], max = 1}
        forge.InventoryList {path = "status.conditions.items", fields = ["name"], max = 1}
    ]
}
assert_legacy_duplicates_preserved = len(_x.lists) == 5 and _x.lists[0].path == _x.lists[1].path
