"""
Positive test — forge.platforms.* are forge.OnExternal presets: each renders
as an ordinary external runtime whose hooks are the platform CLI's, with the
image-less ones addressed by $FORGE_ARTIFACT_* (deploy/external). Their own
fields never reach the rendered runtime, and every OnExternal field can be
set beside them.
"""

import forge
import forge.workloads as fw
import forge.platforms.supabase
import forge.platforms.fly
import forge.platforms.testflight

_edge = fw.Workload {
    name = "edge-functions"
    kind = "tool"
    build = forge.ShellBuild {
        cmd = "tar czf dist/functions.tgz supabase/functions"
        outputs = [forge.BuildOutput {path = "dist/functions.tgz"}]
    }
    runtime = supabase.Functions {project_ref = "abcdefghijklmnopqrst", functions = ["hello", "billing-webhook"]}
}

_api = fw.Workload {
    name = "api"
    image = "registry.fly.io/acme-api"
    build = forge.DockerBuild {}
    runtime = fly.App {app = "acme-api", strategy = "bluegreen", status = ["./scripts/fly-status.sh"]}
}

_ios = fw.Workload {
    name = "ios-app"
    kind = "tool"
    build = forge.ShellBuild {
        cwd = "ios"
        cmd = "bundle exec fastlane build"
        outputs = [forge.BuildOutput {path = "build/Acme.ipa", version_cmd = ["agvtool", "what-version", "-terse"]}]
    }
    runtime = testflight.Upload {
        apple_id = "1234567890"
        bundle_id = "com.acme.app"
        short_version = "2.4.0"
        api_key = "ABC123DEFG"
        api_issuer = "69a6de7f-0000-47e3-e053-5b8c7c11a4d1"
        timeout = 3600
    }
}

# The preset's deploy is a default: a project replaces it outright.
_custom = fw.Workload {
    name = "worker"
    image = "registry.fly.io/acme-worker"
    build = forge.DockerBuild {}
    runtime = fly.App {app = "acme-worker", deploy = ["./scripts/fly-deploy.sh", "$FORGE_IMAGE"]}
}

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [_edge, _api, _ios, _custom]
})
_rt = {w.name: w.runtime for w in output.workloads}

assert_supabase_deploy = _rt["edge-functions"].type == "external" \
    and _rt["edge-functions"].deploy[:2] == ["python3", "-c"] \
    and len(_rt["edge-functions"].deploy[2]) > 0 \
    and _rt["edge-functions"].deploy[3:] == [
    "", "hello", "billing-webhook", "--project-ref", "abcdefghijklmnopqrst", "--use-api"
]
assert_supabase_no_status = _rt["edge-functions"].status == None
assert_supabase_own_fields_not_rendered = "project_ref" not in _rt["edge-functions"] and "functions" not in _rt["edge-functions"]
assert_fly_deploy = _rt["api"].deploy == ["fly", "deploy", "--app", "acme-api", "--image", "$FORGE_IMAGE", "--strategy", "bluegreen"]
assert_fly_keeps_onexternal_fields = _rt["api"].status == ["./scripts/fly-status.sh"] and _rt["api"].platform == "amd64"
assert_testflight_deploy = _rt["ios-app"].deploy == [
    "xcrun", "altool", "--upload-package", "$FORGE_ARTIFACT_FILE", "--type", "ios",
    "--apple-id", "1234567890", "--bundle-id", "com.acme.app",
    "--bundle-version", "$FORGE_ARTIFACT_VERSION", "--bundle-short-version-string", "2.4.0",
    "--apiKey", "ABC123DEFG", "--apiIssuer", "69a6de7f-0000-47e3-e053-5b8c7c11a4d1",
]
assert_testflight_timeout = _rt["ios-app"].timeout == 3600
assert_deploy_is_replaceable = _rt["worker"].deploy == ["./scripts/fly-deploy.sh", "$FORGE_IMAGE"]
# An uploaded App Store build can never be taken back, so a rollback that
# would re-upload an older one is refused (deploy_irreversible.go); a preset
# whose platform redeploys an older artifact declares nothing.
assert_testflight_irreversible = "refuses a build number it has seen" in _rt["ios-app"].irreversible
assert_redeployable_presets_not_irreversible = _rt["api"].irreversible == None and _rt["edge-functions"].irreversible == None
