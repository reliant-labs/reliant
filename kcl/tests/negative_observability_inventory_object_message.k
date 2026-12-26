"""A nested message (a container's termination message) never ships."""
# expect: goes through 'message'
import forge

_o = forge.InventoryList {path = "status.containerStatuses", fields = ["state.terminated.message"]}
