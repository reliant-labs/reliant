"""
Positive test — forge.platforms.vercel, .render and .googleplay are
forge.OnExternal presets like supabase, fly and testflight: each renders as an
ordinary external runtime whose deploy hook is the platform CLI's, the
image-less ones addressed by $FORGE_ARTIFACT_* (deploy/external). Their own
fields never reach the rendered runtime, and every OnExternal field can be
set beside them.
"""

import forge
import forge.workloads as fw
import forge.platforms.vercel
import forge.platforms.render
import forge.platforms.googleplay

_web = fw.Workload {
    name = "web"
    kind = "tool"
    build = forge.ShellBuild {
        cwd = "frontends/web"
        cmd = "vercel build --prod && tar czf vercel-output.tgz .vercel/output"
        outputs = [forge.BuildOutput {path = "vercel-output.tgz", version_cmd = ["git", "rev-parse", "--short", "HEAD"]}]
    }
    runtime = vercel.Project {org_id = "team_AbC123", project_id = "prj_XyZ789"}
}

_preview = fw.Workload {
    name = "web-preview"
    kind = "tool"
    build = forge.ShellBuild {
        cmd = "vercel build && tar czf vercel-output.tgz .vercel/output"
        outputs = [forge.BuildOutput {path = "vercel-output.tgz"}]
    }
    runtime = vercel.Project {org_id = "team_AbC123", project_id = "acme-web", environment = "preview", timeout = 1800}
}

_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api"
    build = forge.DockerBuild {}
    runtime = render.Service {service_id = "srv-abc123def456ghi789jkl0", status = ["./scripts/render-status.sh"]}
}

_android = fw.Workload {
    name = "android-app"
    kind = "tool"
    build = forge.ShellBuild {
        cwd = "android"
        cmd = "./gradlew bundleRelease"
        outputs = [forge.BuildOutput {
            path = "app/build/outputs/bundle/release/app-release.aab"
            version_cmd = ["sh", "-c", "bundletool dump manifest --bundle=\"$FORGE_OUTPUT_FILE\" --xpath=/manifest/@android:versionCode"]
        }]
    }
    runtime = googleplay.Upload {package_name = "com.acme.app", timeout = 3600}
}

_android_beta = fw.Workload {
    name = "android-beta"
    kind = "tool"
    build = forge.ShellBuild {
        cmd = "./gradlew bundleRelease"
        outputs = [forge.BuildOutput {path = "app-release.aab"}]
    }
    runtime = googleplay.Upload {package_name = "com.acme.app", track = "beta", release_status = "draft"}
}

# The preset's deploy is a default: a project replaces it outright.
_custom = fw.Workload {
    name = "worker"
    image = "ghcr.io/acme/worker"
    build = forge.DockerBuild {}
    runtime = render.Service {service_id = "crn-abc123", deploy = ["./scripts/render-deploy.sh", "$FORGE_IMAGE"]}
}

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [_web, _preview, _api, _android, _android_beta, _custom]
})
_rt = {w.name: w.runtime for w in output.workloads}

assert_vercel_deploy = _rt["web"].type == "external" \
    and _rt["web"].deploy[:2] == ["python3", "-c"] \
    and len(_rt["web"].deploy[2]) > 0 \
    and _rt["web"].deploy[3:] == ["team_AbC123", "prj_XyZ789", "vercel", "deploy", "--prebuilt", "--prod"]
assert_vercel_environment = _rt["web-preview"].deploy[3:] == [
    "team_AbC123", "acme-web", "vercel", "deploy", "--prebuilt", "--environment", "preview"
] and _rt["web-preview"].timeout == 1800
assert_vercel_no_status = _rt["web"].status == None
assert_vercel_own_fields_not_rendered = "org_id" not in _rt["web"] and "project_id" not in _rt["web"] and "environment" not in _rt["web"]
assert_render_deploy = _rt["api"].type == "external" and _rt["api"].deploy == [
    "render", "deploys", "create", "srv-abc123def456ghi789jkl0", "--image", "$FORGE_IMAGE",
    "--wait", "--confirm", "--output", "json",
]
assert_render_keeps_onexternal_fields = _rt["api"].status == ["./scripts/render-status.sh"] and _rt["api"].platform == "amd64"
assert_render_own_fields_not_rendered = "service_id" not in _rt["api"]
assert_googleplay_deploy = _rt["android-app"].type == "external" and _rt["android-app"].deploy == [
    "fastlane", "supply", "--aab=$FORGE_ARTIFACT_FILE", "--package_name=com.acme.app",
    "--track=internal", "--release_status=completed",
    "--skip_upload_apk=true", "--skip_upload_metadata=true", "--skip_upload_changelogs=true",
    "--skip_upload_images=true", "--skip_upload_screenshots=true",
]
assert_googleplay_track = _rt["android-beta"].deploy[3:6] == ["--package_name=com.acme.app", "--track=beta", "--release_status=draft"]
assert_googleplay_timeout = _rt["android-app"].timeout == 3600 and _rt["android-app"].status == None
assert_googleplay_own_fields_not_rendered = "package_name" not in _rt["android-app"] and "track" not in _rt["android-app"]
assert_deploy_is_replaceable = _rt["worker"].deploy == ["./scripts/render-deploy.sh", "$FORGE_IMAGE"]
assert_googleplay_irreversible = "refuses a versionCode it has seen" in _rt["android-app"].irreversible
assert_vercel_render_not_irreversible = _rt["web"].irreversible == None and _rt["api"].irreversible == None
