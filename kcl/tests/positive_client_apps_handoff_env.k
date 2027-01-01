"""
Positive test — the broker's sign-in handoff allowlist is derived from the
env's forge.ClientApps: the private-use scheme of each react-native app
(`<app_id lower-cased>:<redirect_path>`) in HANDOFF_REDIRECTS, universal
links in HANDOFF_NATIVE_REDIRECTS, and the built-in sign-in pages switched
on only when the env has no web frontend. A value the author set wins, and an
env without apps renders no handoff env.
"""
# kcl-args: env="dev"

import forge
import forge.workloads as fw

_idp = [
    forge.HostInfra {name = "pg", engine = "postgres", port = 5432}
    forge.HostInfra {name = "idp", engine = "zitadel", port = 8098, idp_database_port = 5432}
]
_api = fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"]}
_id = forge.ManagedIdentity {runtime = forge.IdentityOnHost {infra = "idp"}, roles = [forge.IdentityRole {key = "admin"}]}
_rn = forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", sign_in = True}

_render = lambda apps: [any], extra: [any], vars: {str:str} -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "dev"
        lifecycle = "local"
        infra = _idp
        identity = _id
        client_apps = apps
        frontends = extra
        workloads = [fw.Workload {name = "api", kind = "service", runtime = forge.OnHost {runner = "binary"}, build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}, args = ["server"], env = vars}]
    })
}
_vars = lambda out: any -> {str:} {
    {e.name: e.value for e in {w.name: w for w in out.workloads}["api"].spec.env if e.value}
}

_mobile_only = _vars(_render([_rn], [], {}))
_with_link = _vars(_render([forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", sign_in = True, universal_link = "https://links.acme.dev/auth/handoff/callback", redirect_path = "/auth/cb"}], [], {}))
_with_web = _vars(_render([_rn], [forge.Frontend {name = "web", type = "vite", path = "frontends/web", runtime = forge.OnHost {}}], {}))
_authored = _vars(_render([_rn], [], {HANDOFF_REDIRECTS = "http://127.0.0.1/cb", BUILTIN_AUTH_PAGES = "false"}))
_pages_off = _vars(_render([_rn], [], {BUILTIN_AUTH_PAGES = "false"}))
_none = _vars(_render([], [], {}))

assert_scheme_is_lower_cased_and_dashed = _mobile_only.HANDOFF_REDIRECTS == "com.acme.mobile-app:/auth/handoff/callback"
assert_no_link_no_native_list = "HANDOFF_NATIVE_REDIRECTS" not in _mobile_only
assert_mobile_only_gets_builtin_pages = _mobile_only.BUILTIN_AUTH_PAGES == "true"
assert_custom_path_and_link = _with_link.HANDOFF_REDIRECTS == "com.acme.mobile-app:/auth/cb" and _with_link.HANDOFF_NATIVE_REDIRECTS == "https://links.acme.dev/auth/handoff/callback"
assert_web_frontend_keeps_its_own_pages = "BUILTIN_AUTH_PAGES" not in _with_web and _with_web.HANDOFF_REDIRECTS == "com.acme.mobile-app:/auth/handoff/callback"
assert_author_wins = _authored.HANDOFF_REDIRECTS == "http://127.0.0.1/cb" and _authored.BUILTIN_AUTH_PAGES == "false"
assert_explicit_pages_off_wins = _pages_off.BUILTIN_AUTH_PAGES == "false" and _pages_off.HANDOFF_REDIRECTS == "com.acme.mobile-app:/auth/handoff/callback"
assert_no_apps_no_handoff_env = "HANDOFF_REDIRECTS" not in _none and "BUILTIN_AUTH_PAGES" not in _none
