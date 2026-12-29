"""
Negative test — an access_token is minted by the hosted control plane only, so
generating one into the env's own OpenBao is refused.
"""

# expect: which only the hosted control plane mints

import forge

_s = forge.StoreSource {
    store = forge.OpenBaoStore {}
    data = {"token" = "CP_READ"}
    generate = {"CP_READ" = forge.GeneratedSecret {kind = "access_token", scopes = ["obs:read"]}}
}
