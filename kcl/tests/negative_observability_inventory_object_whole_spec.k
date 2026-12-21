"""Copying a pod template whole would ship its env and args."""
# expect: copies 'template' whole
import forge

_o = forge.InventoryObject {group = "batch", resource = "jobs", fields = ["spec.template"]}
