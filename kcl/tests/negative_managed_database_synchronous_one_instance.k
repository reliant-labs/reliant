"""
Negative test — ManagedDatabase spec: instances = 1, synchronous = {}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: ManagedDatabase.synchronous needs instances >= 2

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {instances = 1, synchronous = {}}
    }]
})
