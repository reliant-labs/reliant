"""
Negative test — the two keys of a seal-key rotation need different ids.
"""

# expect: need different ids

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    openbao = forge.OpenBao {
        seal = forge.StaticSeal {
            key_id = "dev-1"
            previous = forge.StaticSealKey {key_id = "dev-1", key = forge.BootstrapSecret {name = "openbao-unseal-dev-2"}}
        }
    }
})
