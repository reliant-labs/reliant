"""
Negative test — forge.Protection on a hosted bucket's runtime. Only a hosted
workload or frontend has a URL the platform gates; every other schema that
binds forge.OnHosted refuses `protection`.
"""

# expect: Bucket 'uploads': forge.OnHosted.protection gates a hosted workload's or frontend's URL

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    buckets = [forge.Bucket {name = "uploads", runtime = forge.OnHosted {protection = forge.Protection {}}}]
})
