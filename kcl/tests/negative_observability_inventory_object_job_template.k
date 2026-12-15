"""A CronJob's job template holds its pods' env and args."""
# expect: copies 'jobTemplate' whole
import forge

_o = forge.InventoryObject {group = "batch", resource = "cronjobs", fields = ["spec.jobTemplate"]}
