"""What engine-dogfood runs, declared once: the PR reviewer's server, the
caller of the Reliant Engine dogfood (reliant dev-docs/design/engine-dogfood.md).
prod/main.k binds it to Reliant hosting. Adopted with
`forge project new --in-place --kind app`; `forge skill load adopt/deploy`
explains every field.
"""
import forge
import forge.workloads as fw
import forge.tiers

pr_review = fw.Workload {
    name = "pr-review"
    kind = "service"
    # Bare: hosting puts the build under <registry>/<org>/engine-dogfood/pr-review.
    image = "pr-review"
    build = forge.DockerBuild {
        dockerfile = "Dockerfile"
        # The Dockerfile builds @reliantlabs/engine from this checkout. The
        # paths are relative to this project's root, the example's directory.
        build_contexts = {
            engine = "../.."
            sdkts = "../../.."
            web = "../../../../../frontends/web"
        }
    }
    ports = [fw.Port {name = "http", port = 8080, expose = True}]
    env = {
        PORT = "8080"
        # Engine's API. The SDK's default, named so a move is a one-line change.
        RELIANT_ENGINE_URL = "https://api.reliantapi.com"
        PR_REVIEW_WORKFLOW = "pr-review"
        PR_REVIEW_DECIDERS = "OWNER,MEMBER"
        # The app key (the service account's runtime key: runs:start,
        # runs:read, billing:read) and the two webhook secrets. Values are set
        # with `forge secret set --env <env> <NAME>` at cutover, never here.
        RELIANT_ENGINE_KEY = forge.ManagedSecret {name = "RELIANT_ENGINE_KEY"}
        GITHUB_WEBHOOK_SECRET = forge.ManagedSecret {name = "GITHUB_WEBHOOK_SECRET"}
        # Minted by setup.ts, which needs this server's URL, so the first
        # deploy runs without it; /engine refuses every delivery until it is set.
        RELIANT_WEBHOOK_SECRETS = forge.ManagedSecret {name = "RELIANT_WEBHOOK_SECRETS", optional = True}
    }
    # A webhook receiver: hosting's smallest step (125m, and the plan's
    # 4 GiB-per-vCPU band's 512 MiB).
    resources = tiers.Resources {
        cpuRequestMillicores = 125
        cpuLimitMillicores = 125
        memoryRequestBytes = forge.mib(512)
        memoryLimitBytes = forge.mib(512)
    }
    probes = tiers.Probes {readinessPath = "/healthz", livenessPath = "/healthz"}
}
