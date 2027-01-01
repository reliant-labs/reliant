"""
Positive test — the platform presets read back what they deployed and cover
Render's Git-backed services and Play's staged rollouts:

- render.Service and fly.App set a default `status` (a Python reader of the
  platform CLI's JSON) that prints the running digest; a project's own
  `status` still replaces it.
- render.GitService deploys $FORGE_RELEASE_COMMIT through a guard that
  refuses an empty commit, and its `status` reads the live deploy's commit.
- googleplay.Upload's `rollout` adds supply's --rollout; 0 adds nothing.
"""

import forge
import forge.workloads as fw
import forge.platforms.render
import forge.platforms.fly
import forge.platforms.googleplay

_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api"
    build = forge.DockerBuild {}
    runtime = render.Service {service_id = "srv-abc123"}
}

_web = fw.Workload {
    name = "web"
    kind = "service"
    runtime = render.GitService {service_id = "srv-def456", timeout = 1800}
}

_edge = fw.Workload {
    name = "edge"
    image = "registry.fly.io/acme-edge"
    build = forge.DockerBuild {}
    runtime = fly.App {app = "acme-edge"}
}

_android = fw.Workload {
    name = "android-app"
    kind = "tool"
    build = forge.ShellBuild {
        cmd = "./gradlew bundleRelease"
        outputs = [forge.BuildOutput {path = "app-release.aab"}]
    }
    runtime = googleplay.Upload {package_name = "com.acme.app", track = "production", rollout = 0.1}
}

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [_api, _web, _edge, _android]
})
_rt = {w.name: w.runtime for w in output.workloads}

assert_render_image_status = _rt["api"].status[:2] == ["python3", "-c"] \
    and "render" in _rt["api"].status[2] and "deploys" in _rt["api"].status[2] \
    and _rt["api"].status[3:] == ["srv-abc123", "image"]
assert_render_git_deploy = _rt["web"].type == "external" and _rt["web"].deploy[:2] == ["python3", "-c"] \
    and "--commit" in _rt["web"].deploy[2] and "sys.exit" in _rt["web"].deploy[2] \
    and _rt["web"].deploy[3:] == ["srv-def456", "$FORGE_RELEASE_COMMIT"] and _rt["web"].timeout == 1800
assert_render_git_status = _rt["web"].status[3:] == ["srv-def456", "commit"]
assert_render_git_own_fields_not_rendered = "service_id" not in _rt["web"]
assert_fly_status = _rt["edge"].status[:2] == ["python3", "-c"] and "machines" in _rt["edge"].status[2] \
    and _rt["edge"].status[3:] == ["acme-edge"]
assert_googleplay_rollout = _rt["android-app"].deploy[3:7] == [
    "--package_name=com.acme.app", "--track=production", "--release_status=completed", "--rollout=0.1",
] and "rollout" not in _rt["android-app"]
