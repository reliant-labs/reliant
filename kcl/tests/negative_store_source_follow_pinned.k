"""
Negative test — a name cannot be both pinned and followed.
"""

# expect: is also pinned or `immutable`

import forge

_s = forge.StoreSource {
    store = forge.HostedStore {org = "o", env_id = "e"}
    data = {"token" = "CP_READ"}
    pin = {"CP_READ" = 1}
    follow = ["CP_READ"]
}
