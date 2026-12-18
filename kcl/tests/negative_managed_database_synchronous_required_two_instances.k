"""
Negative test — ManagedDatabase spec: instances = 2, synchronous = {dataDurability = "required"}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: ManagedDatabase.synchronous.dataDurability required needs instances >= 3

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {instances = 2, synchronous = {dataDurability = "required"}}
    }]
})
