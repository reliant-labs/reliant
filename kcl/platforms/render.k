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
can pull with. A Git-backed service is `render.GitService` (below).

`status` reads the service's live deploy (`render deploys list --output
json`, the newest 20) and prints its image digest, {"digest": "sha256:...",
"image": ..., "health": "healthy"}, or {"health": "absent"} when none of
them is live, so `forge env verify` proves parity and `forge env deploy`
confirms the digest after the deploy. It needs Python 3 on the runner, as
the deploy needs the Render CLI. Set `status = None` to opt out.

A Git-backed service:

    wl.api | {runtime = render.GitService {service_id = "srv-abc123def456ghi789jkl0"}}

Render builds a Git-backed service from a commit, so `render.GitService`
deploys THE COMMIT THE RELEASE WAS CUT FROM ($FORGE_RELEASE_COMMIT, with
`render deploys create --commit`), never the branch's newest. The workload
has no `image` and no build outputs: `from_commit` (set by the preset) makes
the release pin the commit as the workload's git artifact, so the release
names what the service will build, and promoting an older release redeploys
its commit. Cutting it needs a clean tree and the checkout's remote. A release cut
from a tree with uncommitted changes has no commit to deploy, and the hook
refuses it before Render is asked (an empty `--commit` would deploy the
branch's newest commit). The hook needs Python 3, as `status` does. Turn off
Render's own auto-deploy on the service (Settings, Auto-Deploy: Off), or a
push deploys around forge. `status` prints the live deploy's commit,
{"commit": "<sha>"}, which `forge env verify` compares with the release's.

CLI flags checked against Render CLI v2.44.0 `--help` and
https://render.com/docs/cli-reference (deploys create: --image, --commit,
--wait; deploys list; global --confirm, --output), https://render.com/docs/cli#non-interactive-mode
(RENDER_API_KEY) and https://api-docs.render.com/reference/create-deploy
(imageUrl must match the service's configured image); srv-/crn- ids from
https://render.com/docs/cli-reference (services delete).
"""
import regex
import forge

# _STATUS prints the identity of a Render service's live deploy as a
# forge.OnExternal status document. argv: <service id> <image|commit>. The CLI
# prints the newest 20 deploys, newest first (render-oss/cli
# pkg/tui/views/deployview.go); each is the API's Deploy object, whose
# image.sha is the digest an image deploy resolved to and commit.id the commit
# a Git deploy built (pkg/client/types_gen.go).
_STATUS = r"""
import json, subprocess, sys
service, mode = sys.argv[1], sys.argv[2]
out = subprocess.run(["render", "deploys", "list", service, "--output", "json", "--confirm"],
                     stdout=subprocess.PIPE, check=True).stdout
live = next((d for d in json.loads(out or b"[]") or [] if d.get("status") == "live"), None)
if live is None:
    print(json.dumps({"health": "absent"}))
    sys.exit(0)
doc = {"health": "healthy"}
if mode == "image":
    image = live.get("image") or {}
    sha = image.get("sha") or ""
    if sha and not sha.startswith("sha256:"):
        sha = "sha256:" + sha
    doc["digest"] = sha
    if image.get("ref"):
        doc["image"] = image["ref"]
else:
    doc["commit"] = (live.get("commit") or {}).get("id") or ""
print(json.dumps(doc))
"""

# _GIT_DEPLOY deploys one commit to a Git-backed service. argv: <service id>
# <commit>. An empty commit is refused here: the CLI would read an empty
# --commit as none and deploy the branch's newest commit instead.
_GIT_DEPLOY = r"""
import os, sys
service, commit = sys.argv[1], sys.argv[2]
if not commit:
    sys.exit("render.GitService: the release has no commit to deploy (FORGE_RELEASE_COMMIT is empty: "
             "it was cut from a tree with uncommitted changes, or outside git); nothing was deployed")
os.execvp("render", ["render", "deploys", "create", service, "--commit", commit,
                     "--wait", "--confirm", "--output", "json"])
"""

_SERVICE_ID = r"^(srv|crn)-[a-z0-9]+$"

schema Service(forge.OnExternal):
    """Deploys the release's image to an image-backed Render service with `render deploys create --image`."""
    # The service's id: srv-... (crn-... for a cron job) in its dashboard
    # URL and Settings.
    service_id: str

    deploy = ["render", "deploys", "create", service_id,
        "--image", "$FORGE_IMAGE",
        "--wait", "--confirm", "--output", "json",
    ]
    status = ["python3", "-c", _STATUS, service_id, "image"]

    check:
        regex.match(service_id, _SERVICE_ID), \
            "render.Service.service_id '${service_id}' is not a Render service id (srv-... or crn-...)"

schema GitService(forge.OnExternal):
    """Deploys the commit the release was cut from to a Git-backed Render service with `render deploys create --commit`."""
    # The service's id: srv-... (crn-... for a cron job) in its dashboard
    # URL and Settings.
    service_id: str

    from_commit = True
    deploy = ["python3", "-c", _GIT_DEPLOY, service_id, "$FORGE_RELEASE_COMMIT"]
    status = ["python3", "-c", _STATUS, service_id, "commit"]

    check:
        regex.match(service_id, _SERVICE_ID), \
            "render.GitService.service_id '${service_id}' is not a Render service id (srv-... or crn-...)"
