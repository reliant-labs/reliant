"""
Negative test — backoffLimit is how often a failed one-shot is tried again. A
cron's next attempt is its next tick, so declaring it there is refused, naming
the field, rather than silently dropped.
"""

# expect: Workload.backoffLimit says how often a failed one-shot is tried again
# expect: 'nightly' is a 'cron'

import forge.workloads as fw

_cron = fw.Workload {
    name = "nightly"
    kind = "cron"
    args = ["sweep"]
    schedule = "@daily"
    backoffLimit = 2
}
