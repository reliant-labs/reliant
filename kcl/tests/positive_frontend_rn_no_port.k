"""
Positive test — a native ('rn') frontend that declares no `port` renders the
integer 3000, exactly as it did before `dev_port_auto` existed; a declared port
is rendered verbatim; `dev_port_auto = True` is the explicit opt-in that leaves
the port undeclared (rendered null) so `forge env up` prefers Expo's 8081 for
Metro. A declared port still wins over the opt-in.
"""
# kcl-args: env="dev"

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local"
    frontends = [
        forge.Frontend {name = "legacy", path = "frontends/legacy", type = "rn", runtime = forge.OnHost {}}
        forge.Frontend {name = "mobile", path = "frontends/mobile", type = "rn", dev_port_auto = True, runtime = forge.OnHost {}}
        forge.Frontend {name = "pinned", path = "frontends/pinned", type = "rn", port = 8090, runtime = forge.OnHost {}}
        forge.Frontend {name = "pinned-auto", path = "frontends/pinned-auto", type = "rn", dev_port_auto = True, port = 8091, runtime = forge.OnHost {}}
        forge.Frontend {name = "web", path = "frontends/web", type = "vite", runtime = forge.OnHost {}}
    ]
})

_by_name = {f.name: f for f in output.frontends}

assert_rn_without_port_is_still_3000 = _by_name["legacy"].port == 3000
assert_rn_dev_port_auto_declares_no_port = _by_name["mobile"].port == None
assert_rn_declared_port_is_kept = _by_name["pinned"].port == 8090
assert_declared_port_wins_over_dev_port_auto = _by_name["pinned-auto"].port == 8091
assert_browser_default_is_3000 = _by_name["web"].port == 3000
_legacy = forge.Frontend {name = "legacy", path = "frontends/legacy", type = "rn"}
assert_rn_kcl_default_is_numeric = _legacy.port + 1 == 3001 and "${_legacy.port}" == "3000"
