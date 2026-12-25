"""
Negative test — Bundle.pgo applies to every binary of the env, so naming the
`services` of one profile there is refused.
"""

# expect: Bundle.pgo.services would merge the same services

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    pgo = forge.PGO {enabled = True, services = ["api"]}
})
