"""
Positive test — a mobile app's build declares its debug files as outputs
(BuildOutput.kind + client_app), which a release cut files under the app's
build instead of recording them as shipped files.

An output renders `kind` and `client_app` only when set, so every existing
render is byte-identical.
"""

import forge
import forge.workloads as fw

_android = fw.Workload {
    name = "android-app"
    kind = "tool"
    runtime = forge.BuildOnly {}
    build = forge.ShellBuild {
        cmd = "./gradlew :app:bundleRelease"
        outputs = [
            forge.BuildOutput {
                path = "app/build/outputs/bundle/release/app-release.aab"
                client_app = "corewake-android"
                version_cmd = ["./scripts/version-code.sh"]
            }
            forge.BuildOutput {path = "app/build/outputs/mapping/release/mapping.txt", kind = "mapping", client_app = "corewake-android"}
            forge.BuildOutput {path = "app/build/intermediates/merged_native_libs/release", kind = "elf", client_app = "corewake-android"}
        ]
    }
}

_ios = fw.Workload {
    name = "ios-app"
    kind = "tool"
    runtime = forge.BuildOnly {}
    build = forge.ShellBuild {
        cwd = "ios"
        cmd = "bundle exec fastlane build"
        outputs = [
            forge.BuildOutput {path = "build/Acme.ipa"}
            forge.BuildOutput {path = "build/Acme.xcarchive/dSYMs", kind = "dsym", client_app = "corewake-ios", version_cmd = ["agvtool", "what-version", "-terse"]}
        ]
    }
}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [
            forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}
            forge.ClientApp {name = "corewake-android", platform = "android", app_id = "com.corewake.app"}
        ]
    }
    workloads = [_android, _ios]
})
_w = {w.name: w for w in output.workloads}

assert_android_outputs = _w["android-app"].build.outputs == [
    {"path": "app/build/outputs/bundle/release/app-release.aab", "version_cmd": ["./scripts/version-code.sh"], "client_app": "corewake-android"}
    {"path": "app/build/outputs/mapping/release/mapping.txt", "kind": "mapping", "client_app": "corewake-android"}
    {"path": "app/build/intermediates/merged_native_libs/release", "kind": "elf", "client_app": "corewake-android"}
]
assert_ios_outputs = _w["ios-app"].build.outputs == [
    {"path": "build/Acme.ipa"}
    {"path": "build/Acme.xcarchive/dSYMs", "version_cmd": ["agvtool", "what-version", "-terse"], "kind": "dsym", "client_app": "corewake-ios"}
]
