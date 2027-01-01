"""
Negative test — forge.Protection on a hosted database's runtime.
"""

# expect: ManagedDatabase 'app': forge.OnHosted.protection gates a hosted workload's or frontend's URL

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    databases = [forge.ManagedDatabase {name = "app", runtime = forge.OnHosted {protection = forge.Protection {}}}]
})
