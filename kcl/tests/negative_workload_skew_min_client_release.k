"""
Negative test — WorkloadSkew.min_client_release is a release id, the version
`forge env deploy` cuts, never free text.
"""

# expect: WorkloadSkew.min_client_release 'release 42' must be a release id

import forge

_s = forge.WorkloadSkew {min_client_release = "release 42"}
