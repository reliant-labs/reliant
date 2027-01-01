"""
Positive test — forge.ClientApp.attestation (optional per-app attestation).

An app that verifies something (audit or enforce) renders its attestation under
observability.client_apps[*].attestation with bundle_id / package_name filled
from app_id; an app with none, or with mode off, renders no attestation key, so
its render is what it was before the field.
"""

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [
            forge.ClientApp {
                name = "shop-ios", platform = "ios", app_id = "com.example.shop"
                attestation = forge.ClientAppAttestation {mode = "enforce", ios = forge.ClientAppAttestationIOS {team_id = "ABCDE12345"}}
            }
            forge.ClientApp {
                name = "shop-android", platform = "android", app_id = "com.example.shop"
                attestation = forge.ClientAppAttestation {
                    mode = "audit"
                    android = forge.ClientAppAttestationAndroid {
                        cloud_project_number = "123456789012", credential_secret = "PLAY_INTEGRITY_SA"
                        certificate_sha256 = ["AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"]
                    }
                }
            }
            forge.ClientApp {
                name = "shop-rn", platform = "react-native", app_id = "com.example.rn"
                attestation = forge.ClientAppAttestation {
                    mode = "enforce"
                    ios = forge.ClientAppAttestationIOS {team_id = "ABCDE12345", bundle_id = "com.example.rn.ios", environment = "development"}
                    android = forge.ClientAppAttestationAndroid {cloud_project_number = "1", credential_secret = "PLAY_SA", device_integrity = "strong"}
                }
            }
            forge.ClientApp {name = "shop-off", platform = "ios", app_id = "com.example.off", attestation = forge.ClientAppAttestation {}}
            forge.ClientApp {name = "shop-none", platform = "ios", app_id = "com.example.none"}
        ]
    }
})

_a = output.observability.client_apps

assert_ios = _a[0].attestation.mode == "enforce" and _a[0].attestation.ios.team_id == "ABCDE12345" and _a[0].attestation.ios.bundle_id == "com.example.shop" and _a[0].attestation.ios.environment == "production" and "android" not in _a[0].attestation
assert_android = _a[1].attestation.mode == "audit" and _a[1].attestation.android.package_name == "com.example.shop" and _a[1].attestation.android.credential_secret == "PLAY_INTEGRITY_SA" and _a[1].attestation.android.device_integrity == "device" and len(_a[1].attestation.android.certificate_sha256) == 1
assert_rn = _a[2].attestation.ios.bundle_id == "com.example.rn.ios" and _a[2].attestation.ios.environment == "development" and _a[2].attestation.android.package_name == "com.example.rn" and _a[2].attestation.android.device_integrity == "strong"
assert_off_renders_nothing = "attestation" not in _a[3]
assert_none_renders_nothing = "attestation" not in _a[4]
