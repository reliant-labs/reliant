"""
Legacy linked declarations retain signing metadata on any platform and accept
ports without opting into forge-managed association publication.
"""
import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [
        forge.ClientApp {name = "android", platform = "android", app_id = "com.example.android", universal_link = "https://links.example.com/cb", apple_team_id = "23P64LQTZD"}
        forge.ClientApp {name = "ios", platform = "ios", app_id = "com.example.ios", universal_link = "https://links.example.com/cb", android_cert_fingerprints = ["debug"]}
        forge.ClientApp {name = "port", platform = "react-native", app_id = "com.example.port", universal_link = "https://links.example.com:8443/cb", apple_team_id = "23P64LQTZD", android_cert_fingerprints = ["debug"]}
    ]
})

_a = {a.name: a for a in output.client_apps}
assert_apple_metadata_preserved = _a.android.apple_team_id == "23P64LQTZD"
assert_android_metadata_preserved = _a.ios.android_cert_fingerprints == ["debug"]
assert_port_preserved = _a.port.universal_link == "https://links.example.com:8443/cb" and _a.port.apple_team_id == "23P64LQTZD" and _a.port.android_cert_fingerprints == ["debug"]
assert_no_publication_opt_in = all a in output.client_apps {"associated_site" not in a}
