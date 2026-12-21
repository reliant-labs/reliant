"""
Positive test — the release handshake's browser half reaches the frontend
through its runtime config, which @reliantlabs/forge-web-runtime reads.

  * FORGE_RELEASE is the deploy's release on every web frontend (hosted: in
    the StaticSite spec; elsewhere: config.js), FORGE_RELEASE_SEQ its
    sequence when `release_seqs` names it. No release, no keys.
  * skew renders only what differs from the runtime's defaults:
    SKEW_HANDSHAKE = "false", SKEW_RELOAD when not "prompt",
    SKEW_CHUNK_RELOAD = "false". An undeclared skew renders none.
  * An author's runtime_config entry for the same key wins.
"""

# kcl-args: release_seqs="{\"r30\":300}"

import forge

_fe = lambda name: str, skew: any, rcfg: {str:str} -> forge.Frontend {
    forge.Frontend {
        name = name
        image = "ghcr.io/acme/" + name
        path = name
        type = "vite"
        skew = skew
        runtime_config = rcfg
        runtime = forge.OnHosted {}
    }
}

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    release = "r30"
    control_plane = forge.ControlPlane {}
    frontends = [
        _fe("plain", None, {})
        _fe("nav", forge.FrontendSkew {reload = "navigation", reload_on_chunk_error = False}, {})
        _fe("quiet", forge.FrontendSkew {handshake = False}, {})
        _fe("prompt", forge.FrontendSkew {reload = "prompt"}, {})
        _fe("own", None, {FORGE_RELEASE = "pinned-by-hand"})
    ]
})

_by = {f.name: f for f in _out.frontends}
_spec = lambda name: str -> {str:str} {
    {k: v.value for k, v in _by[name].runtime_config_spec}
}

assert_plain_release = _spec("plain").FORGE_RELEASE == "r30" and _spec("plain").FORGE_RELEASE_SEQ == "300"
assert_plain_no_skew_keys = all k in ["SKEW_HANDSHAKE", "SKEW_RELOAD", "SKEW_CHUNK_RELOAD"] { k not in _spec("plain") }
assert_nav_reload = _spec("nav").SKEW_RELOAD == "navigation" and _spec("nav").SKEW_CHUNK_RELOAD == "false"
assert_quiet_handshake_off = _spec("quiet").SKEW_HANDSHAKE == "false" and "SKEW_RELOAD" not in _spec("quiet")
assert_prompt_is_default = "SKEW_RELOAD" not in _spec("prompt")
assert_author_wins = _spec("own").FORGE_RELEASE == "pinned-by-hand"

# No release (dev): nothing to send; a declared policy still renders.
_dev = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    frontends = [
        forge.Frontend {name = "web", type = "vite", path = "web", skew = forge.FrontendSkew {reload = "off"}, runtime = forge.OnHost {}}
        forge.Frontend {name = "app", type = "rn", path = "app", runtime = forge.OnHost {}}
    ]
})
_dev_by = {f.name: f for f in _dev.frontends}
assert_dev_no_release = "FORGE_RELEASE" not in (_dev_by.web.runtime_config or {})
assert_dev_policy = (_dev_by.web.runtime_config or {}).SKEW_RELOAD == "off"
assert_rn_nothing = "FORGE_RELEASE" not in (_dev_by.app.runtime_config or {})
