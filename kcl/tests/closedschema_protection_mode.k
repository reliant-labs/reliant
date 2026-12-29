"""
Closed-schema test — Protection.modes holds only the three modes the platform
enforces; any other value (an SSO provider, say) fails to compile.
"""

# expect: sso

import forge

_p = forge.Protection {modes = ["sso"]}
