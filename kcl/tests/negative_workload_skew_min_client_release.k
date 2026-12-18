"""
Negative test — WorkloadSkew.min_client_release is a release id, the build id
a frontend reports as service.version, never free text.
"""

# expect: WorkloadSkew.min_client_release 'release 42' must be a frontend release id

import forge

_s = forge.WorkloadSkew {min_client_release = "release 42"}
