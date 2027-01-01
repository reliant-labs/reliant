"""
Negative test — WorkloadSkew.pin_window is whole minutes or hours.
"""

# expect: WorkloadSkew.pin_window must be whole minutes or hours

import forge

_s = forge.WorkloadSkew {pin_window = "90s"}
