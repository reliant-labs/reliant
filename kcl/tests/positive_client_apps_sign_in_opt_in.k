"""
Positive test — native sign-in is an explicit opt-in (`ClientApp.sign_in`,
default False). Neither placement (Bundle.client_apps or the legacy
Observability.client_apps) nor `platform = "react-native"` nor `frontend` nor
`universal_link` signs an app in: without `sign_in = True` the broker gets no
HANDOFF_REDIRECTS and no BUILTIN_AUTH_PAGES (a hosted identity's client_apps is
asserted in positive_identity_hosted_client_apps.k).
`universal_link` stays independent: it is still rendered (it drives the
association files). Two telemetry-only react-native apps may share an app_id.
"""
# kcl-args: env="dev"

import forge
import forge.workloads as fw

_idp = [
    forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
    forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
]
_id = forge.ManagedIdentity {runtime = forge.IdentityOnHost {infra = "idp"}, roles = [forge.IdentityRole {key = "admin"}]}
_web = forge.Frontend {name = "web", type = "vite", path = "frontends/web", runtime = forge.OnHost {}}

_vars = lambda out: any -> {str:} {
    {e.name: e.value for e in {w.name: w for w in out.workloads}["api"].spec.env if e.value}
}
_render = lambda top: [any], legacy: [any], frontends: [any] -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "dev"
        lifecycle = "local"
        infra = _idp
        identity = _id
        client_apps = top
        frontends = frontends
        observability = forge.Observability {local_port = 4318, client_apps = legacy} if legacy else None
        workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}]
    })
}

# Placement, platform, frontend and universal_link: none of them signs in.
_bundle_rn = _render([forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app", frontend = "web"}], [], [_web])
_bundle_rn_mobile_only = _render([forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app"}], [], [])
_legacy_rn = _render([], [forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app"}], [])
_link_only = _render([forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app", universal_link = "https://links.acme.dev/auth/handoff/callback"}], [], [])
# Opted in, on either list.
_signing = _render([forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app", sign_in = True}], [], [])
_signing_legacy = _render([], [forge.ClientApp {name = "rn", platform = "react-native", app_id = "com.acme.app", sign_in = True}], [])
# Two telemetry-only react-native apps share an app_id (an app and its sibling build).
_shared = _render([], [
    forge.ClientApp {name = "rn-a", platform = "react-native", app_id = "com.acme.app"}
    forge.ClientApp {name = "rn-b", platform = "react-native", app_id = "com.acme.app"}
], [])

_no_handoff = lambda out: any -> bool {
    "HANDOFF_REDIRECTS" not in _vars(out) and "HANDOFF_NATIVE_REDIRECTS" not in _vars(out) and "BUILTIN_AUTH_PAGES" not in _vars(out)
}

assert_bundle_rn_signs_nobody_in = _no_handoff(_bundle_rn) and _no_handoff(_bundle_rn_mobile_only)
assert_legacy_rn_signs_nobody_in = _no_handoff(_legacy_rn)
assert_universal_link_alone_allowlists_nothing = _no_handoff(_link_only)
assert_universal_link_is_still_rendered = _link_only.client_apps[0].universal_link == "https://links.acme.dev/auth/handoff/callback" and "sign_in" not in _link_only.client_apps[0]
assert_sign_in_renders_only_when_set = _signing.client_apps[0].sign_in == True and "sign_in" not in _bundle_rn.client_apps[0]
assert_opt_in_allowlists_the_scheme = _vars(_signing).HANDOFF_REDIRECTS == "com.acme.app:/auth/handoff/callback" and _vars(_signing).BUILTIN_AUTH_PAGES == "true"
assert_opt_in_works_from_the_legacy_list = _vars(_signing_legacy).HANDOFF_REDIRECTS == "com.acme.app:/auth/handoff/callback"
assert_telemetry_still_reads_every_app = [a.name for a in _bundle_rn.client_apps] == ["rn"] and [a.name for a in _legacy_rn.observability.client_apps] == ["rn"] and [a.name for a in _shared.observability.client_apps] == ["rn-a", "rn-b"]
assert_telemetry_only_apps_may_share_an_app_id = _no_handoff(_shared) and len(_shared.observability.client_apps) == 2
