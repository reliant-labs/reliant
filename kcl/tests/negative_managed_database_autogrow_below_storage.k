"""
Negative test — ManagedDatabase spec: storageGiB = 20, storageAutogrow = {maxGiB = 10}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: ManagedDatabase.storageAutogrow.maxGiB 10 is below storageGiB 20

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {storageGiB = 20, storageAutogrow = {maxGiB = 10}}
    }]
})
