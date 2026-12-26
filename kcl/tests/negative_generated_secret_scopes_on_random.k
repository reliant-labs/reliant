"""
Negative test — scopes on another kind are refused.
"""

# expect: takes no scopes or ttl_days

import forge

_g = forge.GeneratedSecret {kind = "password", scopes = ["obs:read"]}
