"""
Negative test — ManagedDatabase spec: storageAutogrow = {}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: attribute maxGiB is missing

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {storageAutogrow = {}}
    }]
})
