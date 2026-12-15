"""
Render as a forge.OnExternal preset: forge builds and pushes the image,
records and promotes the release, and `render deploys create --image` runs
that exact digest on an image-backed Render service.

    import forge
    import forge.platforms.render

    # deploy/kcl/prod/main.k
    wl.api | {runtime = render.Service {service_id = "srv-abc123def456ghi789jkl0"}}

`render.Service` IS a forge.OnExternal: every OnExternal field (`status`,
`plan`, `health`, `env`, `working_dir`, `timeout`, `platform`, ...) can be
set beside its own, and `deploy` can be replaced outright. The Render CLI
reads RENDER_API_KEY from the inherited environment (set it in CI, never in
`env`, which is literal KCL). `--wait` holds the hook until the deploy is
live and exits non-zero when it fails, so the deploy's exit is the
platform's verdict; `--confirm` and `--output json` keep it non-interactive.

The service must be image-backed, and Render requires the deployed image's
host, repository and name to match the image the service is configured
with: the workload's `image` registry, with a registry credential Render
can pull with. A Git-backed service is not this preset's: Render builds it
from a commit, not from the release's image.

No `status` is set: add one that prints the digest of the service's live
deploy, {"digest": "sha256:..."}, to let `forge env verify` prove parity
(`deploy/external`).

CLI flags checked against Render CLI v2.44.0 `--help` and
https://render.com/docs/cli-reference (deploys create: --image, --wait;
global --confirm, --output), https://render.com/docs/cli#non-interactive-mode
(RENDER_API_KEY) and https://api-docs.render.com/reference/create-deploy
(imageUrl must match the service's configured image); srv-/crn- ids from
https://render.com/docs/cli-reference (services delete).
"""
import regex
import forge

schema Service(forge.OnExternal):
    """Deploys the release's image to an image-backed Render service with `render deploys create --image`."""
    # The service's id: srv-... (crn-... for a cron job) in its dashboard
    # URL and Settings.
    service_id: str

    deploy = ["render", "deploys", "create", service_id,
        "--image", "$FORGE_IMAGE",
        "--wait", "--confirm", "--output", "json",
    ]

    check:
        regex.match(service_id, r"^(srv|crn)-[a-z0-9]+$"), \
            "render.Service.service_id '${service_id}' is not a Render service id (srv-... or crn-...)"
