"""
Negative test — an access_token with no scopes is refused, naming what it needs.
"""

# expect: kind 'access_token' needs scopes

import forge

_g = forge.GeneratedSecret {kind = "access_token"}
