"""
Positive test — ManagedIdentity.user_id_format: an identity whose accounts
must also be stored where users are keyed by UUID declares "uuid", and the
shape carries it. An identity that declares none carries no key, so its shape
(and hash) is what it was.
"""

import forge
import forge.workloads as fw

_bundle = lambda fmt: str -> any {
    forge.render(forge.Bundle {
        project = "acme"
        env = "prod"
        control_plane = forge.ControlPlane {}
        secret_provider = forge.HostedSecrets {}
        identity = forge.ManagedIdentity {
            roles = [forge.IdentityRole {key = "member"}]
            signup = "open"
            user_id_format = fmt
        }
        workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
    })
}

assert_uuid = _bundle("uuid").identity.user_id_format == "uuid"
assert_default_carries_no_key = "user_id_format" not in _bundle("").identity
