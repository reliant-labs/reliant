"""A container's whole termination state carries its message."""
# expect: copies 'terminated' whole
import forge

_o = forge.InventoryList {path = "status.containerStatuses", fields = ["state.terminated"]}
