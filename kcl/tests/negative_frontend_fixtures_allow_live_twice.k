"""
Negative test — Fixtures.allow_live holds one entry per runtime config key.
"""

# expect: Fixtures.allow_live names a key twice

import forge

_e = forge.LiveOriginExemption {key = "API_URL", reason = "why"}

_f = forge.Fixtures {scenario = "shop", allow_live = [_e, _e]}
