"""
Negative test — a where subsets the rows a table keeps, so it means nothing
beside rows = "none".
"""

# expect: TableMasking.where subsets rows

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {
        allow = [{environments = ["staging"]}]
        masking = {tables = {audit_logs = {rows = "none", where = "id > 10"}}}
    }}}]
})
