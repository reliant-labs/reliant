"""
Positive test — forge.ClientApp on Observability.client_apps.

Each app renders as {name, platform, app_id} under observability.client_apps,
for `forge obs client-key` to mint its publishable ingest key. An env with no
apps renders no client_apps key.
"""

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [
            forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}
            forge.ClientApp {name = "corewake-android", platform = "android", app_id = "com.corewake.app"}
            forge.ClientApp {name = "corewake-rn", platform = "react-native", app_id = "com.corewake.rn", release_health = forge.ClientAppReleaseHealth {crash_free_sessions_min = 0.995, crash_free_users_min = 0.99, min_sessions = 500, max_drop = 0, new_crash_issue_min_events = 3}}
        ]
    }
})

_plain = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {local_port = 4318}
})

_a = output.observability.client_apps
assert_three_apps = len(_a) == 3
assert_declared_values = _a[0].name == "corewake-ios" and _a[0].platform == "ios" and _a[0].app_id == "com.corewake.app"
assert_react_native = _a[2].platform == "react-native"
assert_no_apps_no_key = "client_apps" not in _plain.observability
assert_release_health_defaults = _a[0].release_health.crash_free_sessions_min == 0.99 and _a[0].release_health.min_sessions == 100 and _a[0].release_health.max_drop == 0.01 and _a[0].release_health.crash_free_users_min == 0 and _a[0].release_health.new_crash_issue_min_events == 0
assert_release_health_declared = _a[2].release_health.crash_free_sessions_min == 0.995 and _a[2].release_health.min_sessions == 500 and _a[2].release_health.max_drop == 0 and _a[2].release_health.new_crash_issue_min_events == 3
