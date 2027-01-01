"""
Negative test — ManagedDatabase spec: pooler = {mode = "statement"}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: DatabasePooler.mode must be one of

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {pooler = {mode = "statement"}}
    }]
})
