"""A pull InventoryObject's interval must be a collector duration."""
# expect: interval 'hourly' must be a duration like 300s
import forge

_o = forge.InventoryObject {group = "batch", resource = "jobs", mode = "pull", interval = "hourly"}
