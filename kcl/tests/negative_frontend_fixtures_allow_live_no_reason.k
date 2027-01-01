"""
Negative test — an allow_live entry says why the fixture session may reach a
live origin: a blank reason is refused.
"""

# expect: LiveOriginExemption 'API_URL' needs a reason

import forge

_f = forge.Fixtures {scenario = "shop", allow_live = [forge.LiveOriginExemption {key = "API_URL", reason = "  "}]}
