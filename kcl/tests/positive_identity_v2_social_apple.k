"""
Identity v2: Sign in with Apple. Its private key travels as a secret NAME, no
workload reads it, and its public ids are in the shape.
"""

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    identity = forge.ManagedIdentity {
        social = [
            forge.IdentityGitHub {client_id = "Iv1.abc", client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_GITHUB_CLIENT_SECRET"}}
            forge.IdentityApple {client_id = "com.acme.web", team_id = "ABCDE12345", key_id = "FGHIJ67890", private_key = forge.ManagedSecret {name = "RELIANT_IDENTITY_INPUT_APPLE_PRIVATE_KEY"}}
        ]
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})

_env = {e.name: e for e in {w.name: w for w in output.workloads}["api"].spec.env}
_social = {s.type: s for s in output.identity.social}

assert_apple_key_is_a_name = _social["apple"].client_secret_secret == "RELIANT_IDENTITY_INPUT_APPLE_PRIVATE_KEY"
assert_apple_ids = _social["apple"].client_id == "com.acme.web" and _social["apple"].team_id == "ABCDE12345" and _social["apple"].key_id == "FGHIJ67890"
assert_apple_default_scopes = _social["apple"].scopes == ["name", "email"]
assert_github_unchanged = "team_id" not in _social["github"] and "key_id" not in _social["github"]
assert_no_workload_reads_the_key = all k, e in _env { not e.managedSecret or e.managedSecret.name != "RELIANT_IDENTITY_INPUT_APPLE_PRIVATE_KEY" }
