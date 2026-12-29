"""
Negative test — a column strategy is one of forge/pkg/dbmask's.
"""

# expect: TableMasking.columns{} must be one of

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {
        allow = [{environments = ["staging"]}]
        masking = {tables = {users = {columns = {email = "scramble"}}}}
    }}}]
})
