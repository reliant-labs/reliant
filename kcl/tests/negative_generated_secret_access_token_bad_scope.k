"""
Negative test — a scope that is not a control-plane scope is refused.
"""

# expect: are not control-plane scopes

import forge

_g = forge.GeneratedSecret {kind = "access_token", scopes = ["Obs Read"]}
