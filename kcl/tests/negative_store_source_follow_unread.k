"""
Negative test — follow names a store name the Secret does not carry.
"""

# expect: names a store name no `data` entry reads

import forge

_s = forge.StoreSource {
    store = forge.HostedStore {org = "o", env_id = "e"}
    data = {"token" = "CP_READ"}
    follow = ["OTHER"]
}
