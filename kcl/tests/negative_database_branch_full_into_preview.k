"""
Negative test — a preview instance runs a pull request's code, so it never
branches another env's data unmasked.
"""

# kcl-args: env=preview-pr-3 forge_preview_of=preview forge_preview_expires_at="2026-11-15T12:00:00Z"
# expect: branches full (unmasked) data into a preview instance
# expect: shop

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branchFrom = {environment = "prod", form = "full"}}}]
})
