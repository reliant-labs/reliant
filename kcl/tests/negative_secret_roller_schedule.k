"""
Negative test — the roller's schedule must be a cron expression.
"""

# expect: must be a five-field cron expression

import forge

_r = forge.SecretRoller {schedule = "every 5m"}
