"""
Fly.io as a forge.OnExternal preset: forge builds and pushes the image,
records and promotes the release, and `fly deploy` runs that exact digest.

    import forge
    import forge.platforms.fly

    # deploy/kcl/prod/main.k
    wl.api | {runtime = fly.App {app = "acme-api"}}

`fly.App` IS a forge.OnExternal: every OnExternal field (`status`, `plan`,
`health`, `env`, `working_dir`, `timeout`, `platform`, ...) can be set beside
its own, and `deploy` can be replaced outright. `fly deploy` reads the app's
fly.toml from the hook's working_dir (or `config`) and FLY_API_TOKEN from the
inherited environment (set it in CI, never in `env`, which is literal KCL).
The image must be in a registry Fly can pull: the workload's `image`
registry, with its credentials, or registry.fly.io.

`status` reads the app's machines (`fly machines list --json`) and prints the
digest they run, {"digest": "sha256:...", "health": "healthy"}, so `forge env
verify` proves parity and `forge env deploy` confirms the digest after the
deploy. Machines running different digests (a deploy in progress, or one that
stopped halfway) print no digest and health "degraded"; an app with no
machines prints health "absent". A stopped machine counts: Fly's auto-stop
stops idle ones. It needs Python 3 on the runner; set `status = None` to opt
out. The JSON shape is fly-go's Machine (`image_ref.digest`, `state`).
"""
import regex
import forge

# _STATUS prints the digest a Fly app's machines run as a forge.OnExternal
# status document. argv: <app>.
_STATUS = r"""
import json, subprocess, sys
out = subprocess.run(["fly", "machines", "list", "--app", sys.argv[1], "--json"],
                     stdout=subprocess.PIPE, check=True).stdout
machines = [m for m in json.loads(out or b"[]") or []
            if m.get("state") not in ("destroyed", "destroying")]
digests = set()
for m in machines:
    d = (m.get("image_ref") or {}).get("digest") or ""
    if d and not d.startswith("sha256:"):
        d = "sha256:" + d
    digests.add(d)
if not machines:
    print(json.dumps({"health": "absent"}))
elif len(digests) == 1 and "" not in digests:
    print(json.dumps({"digest": digests.pop(), "health": "healthy"}))
else:
    print("fly: the app's machines run %d different images" % len(digests), file=sys.stderr)
    print(json.dumps({"health": "degraded"}))
"""

schema App(forge.OnExternal):
    """Deploys the release's image to a Fly.io app with `fly deploy --image`."""
    # The Fly app name.
    app: str
    # The fly.toml to read (`--config`); "" is fly.toml in the hook's
    # working_dir.
    config: str = ""
    # The deploy strategy (`--strategy`): rolling, immediate, canary or
    # bluegreen; "" is fly.toml's, else Fly's default.
    strategy: str = ""

    deploy = ["fly", "deploy", "--app", app, "--image", "$FORGE_IMAGE"] \
        + (["--config", config] if config else []) \
        + (["--strategy", strategy] if strategy else [])
    status = ["python3", "-c", _STATUS, app]

    check:
        regex.match(app, r"^[a-z0-9][a-z0-9-]*$"), \
            "fly.App.app '${app}' is not a Fly app name (lowercase letters, digits and hyphens)"
        strategy in ["", "rolling", "immediate", "canary", "bluegreen"], \
            "fly.App.strategy '${strategy}' is not one of rolling, immediate, canary, bluegreen"
