"""Nested maxes multiply: one declared list ships at most 64 elements in all."""
# expect: max 8 times the 16 elements around it is 128
import forge

_x = forge.InventoryObject {resource = "clusterqueues", lists = [forge.InventoryList {path = "spec.resourceGroups", max = 4, lists = [forge.InventoryList {path = "flavors", fields = ["name"], max = 4, lists = [forge.InventoryList {path = "resources", fields = ["name"], max = 8}]}]}]}
