"""
Positive test — on a HOSTED identity the broker's handoff allowlist is derived
from the env's forge.ClientApps exactly as on the host-run one: a hosted broker
workload gets HANDOFF_REDIRECTS (the private-use scheme of each react-native
app) and HANDOFF_NATIVE_REDIRECTS (universal links), and a value the author set
wins. Nothing is registered at the identity provider for a native app: the
allowlist is the broker's own.
"""

import forge
import forge.workloads as fw

_render = lambda apps: [any], vars: {str:str} -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        control_plane = forge.ControlPlane {}
        secret_provider = forge.HostedSecrets {}
        identity = forge.ManagedIdentity {roles = [forge.IdentityRole {key = "admin"}]}
        client_apps = apps
        workloads = [fw.Workload {name = "api", kind = "service", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}, ports = [fw.Port {name = "http", port = 8080, expose = True}], env = vars}]
    })
}
_env = lambda out: any -> {str:} {
    {e.name: e.value for e in {w.name: w for w in out.workloads}["api"].spec.env if e.value}
}

_rn = forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", sign_in = True}
_link = forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", sign_in = True, universal_link = "https://links.acme.dev/auth/handoff/callback"}

_plain = _env(_render([_rn], {}))
_with_link = _env(_render([_link], {}))
_authored = _env(_render([_rn], {HANDOFF_REDIRECTS = "com.acme.other:/cb,com.acme.mobile-app:/auth/handoff/callback", HANDOFF_BASE_URL = "https://api.acme.dev"}))
_none = _env(_render([], {}))
_telemetry_only = _env(_render([forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.Mobile_App", universal_link = "https://links.acme.dev/auth/handoff/callback"}], {}))

assert_hosted_broker_gets_the_scheme = _plain.HANDOFF_REDIRECTS == "com.acme.mobile-app:/auth/handoff/callback"
assert_no_link_no_native_list = "HANDOFF_NATIVE_REDIRECTS" not in _plain
assert_universal_link = _with_link.HANDOFF_NATIVE_REDIRECTS == "https://links.acme.dev/auth/handoff/callback"
assert_author_wins = _authored.HANDOFF_REDIRECTS == "com.acme.other:/cb,com.acme.mobile-app:/auth/handoff/callback" and _authored.HANDOFF_BASE_URL == "https://api.acme.dev"
_separators = [" ", "\t", "\n", ", \t\n"]
_separator_envs = [_env(_render([_link], {
    HANDOFF_REDIRECTS = "com.acme.other:/cb${s}com.acme.mobile-app:/auth/handoff/callback"
    HANDOFF_NATIVE_REDIRECTS = "https://links.acme.dev/other${s}https://links.acme.dev/auth/handoff/callback"
})) for s in _separators]
assert_authored_whitespace_lists = all e in _separator_envs {
    "com.acme.mobile-app:/auth/handoff/callback" in e.HANDOFF_REDIRECTS and "https://links.acme.dev/auth/handoff/callback" in e.HANDOFF_NATIVE_REDIRECTS
}
assert_no_apps_no_handoff_env = "HANDOFF_REDIRECTS" not in _none
assert_telemetry_only_app_gets_no_handoff_env = "HANDOFF_REDIRECTS" not in _telemetry_only and "HANDOFF_NATIVE_REDIRECTS" not in _telemetry_only
