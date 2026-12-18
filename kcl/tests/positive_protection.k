"""
Positive test — forge.Protection on a hosted binding resolves to the render's
`protection` (the release shape's), one entry per protected binding.

In a preview instance (Bundle.preview) an undeclared hosted frontend or
port-exposing hosted workload is protected by default (org members and bypass
tokens, source "preview_default"); an explicit `modes = []` keeps it public. In
every other env an undeclared binding is public, so an env that declares no
protection renders no key at all. A hosted workload with no exposed port has no
URL, so it is never in the list.
"""

import forge
import forge.workloads as fw

_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api:v1"
    ports = [fw.Port {name = "http", port = 8080, expose = True}]
    runtime = forge.OnHosted {}
}
_worker = fw.Workload {
    name = "worker"
    image = "ghcr.io/acme/worker:v1"
    runtime = forge.OnHosted {}
}
_site = lambda name: str, rt: forge.OnHosted -> forge.Frontend {
    forge.Frontend {
        name = name, image = "ghcr.io/acme/" + name, path = name, type = "vite", public_dir = "dist"
        runtime = rt
    }
}
_frontends = [
    _site("docs", forge.OnHosted {})
    _site("www", forge.OnHosted {protection = forge.Protection {modes = []}})
    _site("admin", forge.OnHosted {protection = forge.Protection {
        modes = ["password", "org_members"]
        password = forge.ManagedSecret {name = "ADMIN_PASSWORD"}
        exempt_paths = ["/webhooks/stripe", "/.well-known"]
        session_hours = 12
    }})
]

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    preview = forge.Preview {of = "preview", expires_at = "2026-11-15T12:00:00Z", source = "pr-12"}
    workloads = [_api, _worker]
    frontends = _frontends
})

_persistent = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [_api, _worker]
    frontends = _frontends
})

_undeclared = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [_api, _worker]
    frontends = [_site("docs", forge.OnHosted {})]
})

_by = {p.target: p for p in output.protection}
assert_sorted_by_target = [p.target for p in output.protection] == ["admin", "api", "docs"]
assert_preview_default_frontend = _by.docs == {"target": "docs", "modes": ["bypass_token", "org_members"], "session_hours": 168, "source": "preview_default"}
assert_preview_default_workload = _by.api.modes == ["bypass_token", "org_members"] and _by.api.source == "preview_default"
assert_explicit_public_has_no_entry = "www" not in _by
assert_portless_workload_has_no_entry = "worker" not in _by
assert_declared_written_out = _by.admin == {
    "target": "admin"
    "modes": ["org_members", "password"]
    "password_secret": "ADMIN_PASSWORD"
    "exempt_paths": ["/.well-known", "/webhooks/stripe"]
    "session_hours": 12
    "source": "declared"
}
assert_persistent_keeps_only_declared = [p.target for p in _persistent.protection] == ["admin"]
assert_public_env_renders_no_key = "protection" not in _undeclared or not _undeclared.protection
