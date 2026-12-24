"""prod: the PR reviewer on Reliant hosting, in the reliant-labs org.

The only env: the dogfood runs against prod Engine (the `engine` and
`service_accounts` entitlements are granted per org, in prod). Deploying it is
cutover step 6 of reliant dev-docs/design/engine-dogfood.md §9, after the
Engine stack has merged and the owner has said go. Before the first deploy:

    reliant forge secret set --env prod RELIANT_ENGINE_KEY      # the runtime key, on stdin
    reliant forge secret set --env prod GITHUB_WEBHOOK_SECRET   # the GitHub org webhook's secret

and set _github_installation below. After it, setup.ts prints the Engine
endpoint's secret: `reliant forge secret set --env prod RELIANT_WEBHOOK_SECRETS`.
"""
import forge
import forge.workloads as fw
import ..workloads as wl

# The org's Reliant GitHub App installation the reviewer reads and posts as
# (cutover step 5; owner decision, 2026-12-15): its numeric installation id,
# which is not a secret. There is no bot account and no token to rotate. The
# workflow names it as the connection `controlplane:github-app:<id>`; the server
# refuses to start while it is empty.
_github_installation = ""
_github_connection = "controlplane:github-app:" + _github_installation if _github_installation else ""

# The rollout (§9 step 9), one edit and one redeploy each:
#   dark:  _sample = "0",   _repos = all three   (deployed, starts nothing)
#   smoke: _sample = "100", _repos = "reliant-labs/forge"
#   ramp:  _sample = "25",  _repos = all three   (owner decision, 2026-12-01)
_sample = "0"
_repos = "reliant-labs/reliant,reliant-labs/forge,reliant-labs/control-plane"

_hosted = lambda w: fw.Workload -> fw.Workload {
    w | {runtime = forge.OnHosted {}}
}

_bundle = forge.Bundle {
    project = "engine-dogfood"
    control_plane = forge.ControlPlane {}
    workloads = [
        _hosted(wl.pr_review) | {
            env = wl.pr_review.env | {
                PR_REVIEW_REPOS = _repos
                PR_REVIEW_SAMPLE_PERCENT = _sample
                PR_REVIEW_GITHUB_CONNECTION = _github_connection
            }
        }
    ]
    secret_provider = forge.HostedSecrets {}
}
output = forge.render(_bundle)
