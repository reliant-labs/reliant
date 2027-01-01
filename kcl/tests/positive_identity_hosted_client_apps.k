"""
Positive test — a mobile app (forge.ClientApp) on a HOSTED identity. The shape
records the app with the redirects forge resolved, and, because the env has no
web frontend, names the broker workload whose public origin is the sign-in
origin. Only an app that sets `sign_in = True` is recorded: an app that does not
(telemetry-only, whatever its platform) is not, and an env whose only apps are
such records none. No application is added to the identity: nothing is registered at the
identity provider for a native app. An env with a web frontend names no origin
workload, and an env with no apps records none.
"""

import forge
import forge.workloads as fw

_api = fw.Workload {name = "api", kind = "service", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}, ports = [fw.Port {name = "http", port = 8080, expose = True}]}
_app = forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", sign_in = True, universal_link = "https://links.acme.dev/auth/handoff/callback", frontend = "mobile"}
_mobile = forge.Frontend {name = "mobile", type = "rn", path = "frontends/mobile", runtime = forge.OnHost {}}
_web = forge.Frontend {name = "web", type = "vite", path = "frontends/web", runtime = forge.OnHost {}}

_render = lambda apps: [any], frontends: [any] -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        control_plane = forge.ControlPlane {}
        secret_provider = forge.HostedSecrets {}
        identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "admin"}]}
        client_apps = apps
        frontends = frontends
        workloads = [_api]
    })
}

_only = _render([_app], [_mobile]).identity
_web_too = _render([_app], [_mobile, _web]).identity
_none = _render([], []).identity
_telemetry_only = _render([forge.ClientApp {name = "acme-telemetry", platform = "react-native", app_id = "com.acme.telemetry", universal_link = "https://links.acme.dev/auth/handoff/callback"}], [_mobile]).identity

assert_app_is_recorded_with_resolved_redirects = len(_only.client_apps) == 1 and _only.client_apps[0].name == "acme-mobile" and _only.client_apps[0].frontend == "mobile"
assert_scheme_redirect = _only.client_apps[0].redirects == ["com.acme.mobile-app:/auth/handoff/callback"]
assert_universal_link = _only.client_apps[0].native_redirects == ["https://links.acme.dev/auth/handoff/callback"]
assert_no_native_idp_application = len(_only.applications) == 1 and _only.applications[0].kind == "native_broker"
assert_mobile_only_names_the_origin_workload = _only.applications[0].login_origin_workload == "api"
assert_web_frontend_derives_the_origin = not _web_too.applications[0].login_origin_workload
assert_no_apps_records_none = not _none.client_apps and not _none.applications[0].login_origin_workload
assert_telemetry_only_app_is_not_recorded = not _telemetry_only.client_apps and not _telemetry_only.applications[0].login_origin_workload
