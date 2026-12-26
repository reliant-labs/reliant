"""
Negative test — a build output names a forge.ClientApp the env does not
declare: its debug files would be filed under an app nothing reads.
"""

# expect: a build output names a forge.ClientApp this env does not declare
# expect: android-app: app/build/outputs/mapping/release/mapping.txt (client_app corewake-androd)

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake-android", platform = "android", app_id = "com.corewake.app"}]
    }
    workloads = [fw.Workload {
        name = "android-app"
        kind = "tool"
        runtime = forge.BuildOnly {}
        build = forge.ShellBuild {
            cmd = "./gradlew :app:bundleRelease"
            outputs = [forge.BuildOutput {path = "app/build/outputs/mapping/release/mapping.txt", kind = "mapping", client_app = "corewake-androd"}]
        }
    }]
})
