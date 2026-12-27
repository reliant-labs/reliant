"""
Positive test — signing identities with no universal_link were accepted before
universal links existed, on any platform. They stay accepted, and inactive.
"""

import forge

_fp = "AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB:AB"

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [
        forge.ClientApp {name = "droid", platform = "android", app_id = "com.corewake.droid", apple_team_id = "23P64LQTZD"}
        forge.ClientApp {name = "ios", platform = "ios", app_id = "com.corewake.ios", android_cert_fingerprints = [_fp]}
    ]
})

_a = {a.name: a for a in output.client_apps}
assert_team_id_alone_is_accepted = _a.droid.apple_team_id == "23P64LQTZD" and "universal_link" not in _a.droid
assert_fingerprints_alone_are_accepted = _a.ios.android_cert_fingerprints == [_fp] and "universal_link" not in _a.ios
