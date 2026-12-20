"""
Positive test — the release handshake's service half: the environment
forge/pkg/serverkit.ReleaseConfigFromEnv reads.

  * FORGE_RELEASE is Bundle.release on every workload that runs a process;
    no release, no key (forge reports only what it knows).
  * FORGE_RELEASE_SEQ is the release's sequence from `-D release_seqs`;
    absent when the option does not name the release.
  * FORGE_MIN_CLIENT_RELEASE is a service's skew.min_client_release, and
    FORGE_MIN_CLIENT_RELEASE_SEQ its sequence from `release_seqs` — without
    one the floor is named but not enforced.
  * An author's own value for any of them wins.
"""

# kcl-args: release_seqs="{\"r30\":300,\"r20\":200}"

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/acme"}

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    release = "r30"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [
        fw.Workload {name = "api", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r20"}, runtime = forge.OnHost {}}
        fw.Workload {name = "unresolved", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r05"}, runtime = forge.OnHost {}}
        fw.Workload {name = "plain", build = _go, args = ["server"], runtime = forge.OnHost {}}
        fw.Workload {name = "worker", kind = "worker", build = _go, args = ["work"], runtime = forge.OnHost {}}
        fw.Workload {name = "own", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r20"}, env = {FORGE_RELEASE = "mine", FORGE_MIN_CLIENT_RELEASE = "my-floor"}, runtime = forge.OnHost {}}
        fw.Workload {name = "own-pair", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r20"}, env = {FORGE_RELEASE = "mine", FORGE_RELEASE_SEQ = "900", FORGE_MIN_CLIENT_RELEASE = "my-floor", FORGE_MIN_CLIENT_RELEASE_SEQ = "800"}, runtime = forge.OnHost {}}
        fw.Workload {name = "own-seq", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r20"}, env = {FORGE_RELEASE_SEQ = "301", FORGE_MIN_CLIENT_RELEASE_SEQ = "201"}, runtime = forge.OnHost {}}
        fw.Workload {name = "a-tool", kind = "tool", build = _go, args = ["x"], runtime = forge.OnHost {}}
    ]
})

_w = {w.name: w for w in _out.workloads}
_env = lambda o: any, name: str -> {str:str} {
    {e.name: e.value for e in ([w for w in o.workloads if w.name == name][0].spec.env or []) if "value" in e}
}

assert_api_release = _env(_out, "api").FORGE_RELEASE == "r30"
assert_api_seq = _env(_out, "api").FORGE_RELEASE_SEQ == "300"
assert_api_floor = _env(_out, "api").FORGE_MIN_CLIENT_RELEASE == "r20"
assert_api_floor_seq = _env(_out, "api").FORGE_MIN_CLIENT_RELEASE_SEQ == "200"

# A floor release_seqs does not name: declared, not enforceable.
assert_unresolved_floor = _env(_out, "unresolved").FORGE_MIN_CLIENT_RELEASE == "r05"
assert_unresolved_no_seq = "FORGE_MIN_CLIENT_RELEASE_SEQ" not in _env(_out, "unresolved")

assert_plain_no_floor = "FORGE_MIN_CLIENT_RELEASE" not in _env(_out, "plain") and _env(_out, "plain").FORGE_RELEASE == "r30"
assert_worker_release = _env(_out, "worker").FORGE_RELEASE == "r30" and _env(_out, "worker").FORGE_RELEASE_SEQ == "300"
assert_author_wins = _env(_out, "own").FORGE_RELEASE == "mine" and _env(_out, "own").FORGE_MIN_CLIENT_RELEASE == "my-floor"
assert_author_ids_no_seq = "FORGE_RELEASE_SEQ" not in _env(_out, "own") and "FORGE_MIN_CLIENT_RELEASE_SEQ" not in _env(_out, "own")
assert_author_pairs = _env(_out, "own-pair").FORGE_RELEASE == "mine" and _env(_out, "own-pair").FORGE_RELEASE_SEQ == "900" and _env(_out, "own-pair").FORGE_MIN_CLIENT_RELEASE == "my-floor" and _env(_out, "own-pair").FORGE_MIN_CLIENT_RELEASE_SEQ == "800"
assert_author_sequences = _env(_out, "own-seq").FORGE_RELEASE == "r30" and _env(_out, "own-seq").FORGE_RELEASE_SEQ == "301" and _env(_out, "own-seq").FORGE_MIN_CLIENT_RELEASE == "r20" and _env(_out, "own-seq").FORGE_MIN_CLIENT_RELEASE_SEQ == "201"
assert_tool_none = "FORGE_RELEASE" not in _env(_out, "a-tool")

# No release: nothing to report, and a floor alone is still named.
_unbound = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    workloads = [fw.Workload {name = "api", build = _go, args = ["server"], skew = forge.WorkloadSkew {min_client_release = "r20"}, runtime = forge.OnHost {}}]
})
assert_unbound_no_release = "FORGE_RELEASE" not in _env(_unbound, "api") and "FORGE_RELEASE_SEQ" not in _env(_unbound, "api")
assert_unbound_floor_named = _env(_unbound, "api").FORGE_MIN_CLIENT_RELEASE == "r20"
