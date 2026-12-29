"""Container statuses copied as a field carry termination messages."""
# expect: copies 'containerStatuses' whole
import forge

_o = forge.InventoryObject {resource = "pods", fields = ["status.containerStatuses"]}
