"""
Negative test — the previous seal key is a second BootstrapSecret, not another
version of the current one (which is read at its first version forever).
"""

# expect: needs a second secret

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    openbao = forge.OpenBao {
        seal = forge.StaticSeal {
            key_id = "dev-2"
            key = forge.BootstrapSecret {name = "openbao-unseal-dev"}
            previous = forge.StaticSealKey {key_id = "dev-1", key = forge.BootstrapSecret {name = "openbao-unseal-dev"}}
        }
    }
})
