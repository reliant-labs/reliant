"""
Positive test — a ClientApp's association inputs: the team id, per-env
fingerprints (a literal, or "debug" for this machine's keystore) and the
associated site render only when declared, and an app with a universal link
and no inputs renders none of them. None of it depends on `sign_in`: the
association files are driven by `universal_link` alone, and an app that does
not sign in still renders its link.
"""

import forge

_fp = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    client_apps = [
        forge.ClientApp {
            name = "corewake"
            platform = "react-native"
            app_id = "com.corewake.app"
            universal_link = "https://links.corewake.dev/auth/handoff/callback"
            apple_team_id = "23P64LQTZD"
            android_cert_fingerprints = ["debug", _fp]
            associated_site = "web"
        }
        forge.ClientApp {name = "plain", platform = "react-native", app_id = "com.corewake.plain", universal_link = "https://links.corewake.dev/auth/handoff/callback"}
    ]
})

_a = {a.name: a for a in output.client_apps}
assert_inputs_render = _a.corewake.apple_team_id == "23P64LQTZD" and _a.corewake.android_cert_fingerprints == ["debug", _fp] and _a.corewake.associated_site == "web"
assert_undeclared_inputs_absent = "apple_team_id" not in _a.plain and "android_cert_fingerprints" not in _a.plain and "associated_site" not in _a.plain
assert_link_is_independent_of_sign_in = _a.corewake.universal_link == "https://links.corewake.dev/auth/handoff/callback" and "sign_in" not in _a.corewake and _a.plain.universal_link == "https://links.corewake.dev/auth/handoff/callback"
