"""An InventoryObject list field through env would ship credentials."""
# expect: goes through 'env', which carries credentials or free text
import forge

_o = forge.InventoryObject {resource = "pods", lists = [forge.InventoryList {path = "spec.containers", fields = ["name", "env"]}]}
