"""
Negative test — the roller's release owner must be a consumer name.
"""

# expect: SecretRoller.release_owner must name an explicit manifest consumer

import forge

_r = forge.SecretRoller {release_owner = "The Roller"}
