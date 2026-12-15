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

No `status` is set: add one that prints the digest the app's machines run,
{"digest": "sha256:..."}, to let `forge env verify` prove parity
(`deploy/external` has the recipe).
"""
import regex
import forge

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

    check:
        regex.match(app, r"^[a-z0-9][a-z0-9-]*$"), \
            "fly.App.app '${app}' is not a Fly app name (lowercase letters, digits and hyphens)"
        strategy in ["", "rolling", "immediate", "canary", "bluegreen"], \
            "fly.App.strategy '${strategy}' is not one of rolling, immediate, canary, bluegreen"
