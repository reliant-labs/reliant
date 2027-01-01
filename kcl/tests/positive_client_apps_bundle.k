"""
Positive test — forge.ClientApp on Bundle.client_apps, the single declaration
of a mobile app. Native sign-in reads it with observability OFF; an app also
declared on the deprecated Observability.client_apps is the same app and the
two lists merge, Bundle.client_apps first.
"""

import forge

_signin = forge.ClientApp {
    name = "corewake"
    platform = "react-native"
    app_id = "com.corewake.app"
    sign_in = True
    redirect_path = "/auth/cb"
    universal_link = "https://links.corewake.dev/auth/handoff/callback"
    apple_team_id = "ABCDE12345"
    android_cert_fingerprints = ["AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"]
}

# Identity must not depend on telemetry: no observability at all.
output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [_signin]
})

# The deprecated placement is still read, and merges with the new one.
_merged = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [_signin]
    observability = forge.Observability {
        local_port = 4318
        client_apps = [
            forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app"}
            forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}
        ]
    }
})

_legacy_only = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}]
    }
})

_plain = forge.render(forge.Bundle {project = "demo", env = "prod"})

_a = output.client_apps
assert_one_app_without_observability = len(_a) == 1 and "observability" not in output
assert_declared_values = _a[0].name == "corewake" and _a[0].platform == "react-native" and _a[0].app_id == "com.corewake.app"
assert_signin_fields_render = _a[0].sign_in == True and _a[0].redirect_path == "/auth/cb" and _a[0].universal_link == "https://links.corewake.dev/auth/handoff/callback" and _a[0].apple_team_id == "ABCDE12345" and len(_a[0].android_cert_fingerprints) == 1
assert_merged_is_one_list = [a.name for a in _merged.client_apps] == ["corewake", "corewake-ios"]
assert_observability_sees_the_merge = [a.name for a in _merged.observability.client_apps] == ["corewake", "corewake-ios"]
assert_legacy_only_renders_as_it_always_did = "client_apps" not in _legacy_only and [a.name for a in _legacy_only.observability.client_apps] == ["corewake-ios"]
assert_optional_fields_absent_by_default = "sign_in" not in _legacy_only.observability.client_apps[0] and "redirect_path" not in _legacy_only.observability.client_apps[0] and "universal_link" not in _legacy_only.observability.client_apps[0]
assert_no_apps_no_key = "client_apps" not in _plain
