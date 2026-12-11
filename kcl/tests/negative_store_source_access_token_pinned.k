"""
Negative test — a minted access_token rotates (a new store version each time),
so pinning it is refused.
"""

# expect: kind 'access_token' and pinned or `immutable`

import forge

_s = forge.StoreSource {
    store = forge.HostedStore {org = "o", env_id = "e"}
    data = {"token" = "CP_READ"}
    generate = {"CP_READ" = forge.GeneratedSecret {kind = "access_token", scopes = ["obs:read"]}}
    pin = {"CP_READ" = 1}
}
