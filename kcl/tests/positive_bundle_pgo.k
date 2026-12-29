"""
Positive test — an env's PGO opt-in (Bundle.pgo).

  * it renders as the env's own `pgo`, `enabled` only when set;
  * a build that declares nothing renders nothing: forge resolves it;
  * an env that turns PGO off stops its workloads collecting what only PGO
    reads, except one whose build opts in.
"""

import forge
import forge.workloads as fw

_rt = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo"}}
_bundle = lambda p: any -> any {
    forge.render(forge.Bundle {
        project = "demo"
        pgo = p
        workloads = [
            fw.Workload {name = "go", image = "localhost:5050/a", build = forge.GoBuild {cmd = "./cmd/demo"}, runtime = _rt}
            fw.Workload {name = "go-on", image = "localhost:5050/b", build = forge.GoBuild {cmd = "./cmd/tool", pgo = forge.PGO {enabled = True}}, runtime = _rt}
            fw.Workload {name = "docker", image = "localhost:5050/c", build = forge.DockerBuild {}, runtime = _rt}
        ]
    })
}
_env = lambda o: any, n: str -> any {
    {e.name: e.value for e in ([w for w in o.workloads if w.name == n][0].spec.env or []) if "value" in e}
}

_on = _bundle(forge.PGO {enabled = True})
_off = _bundle(forge.PGO {enabled = False})
_from = _bundle(forge.PGO {from_env = "prod"})

assert_on = _on.pgo.enabled == True and _on.pgo.since == "168h"
assert_unset_enabled_is_absent = "enabled" not in _from.pgo and _from.pgo.from_env == "prod"
assert_build_on_is_marked = [w for w in _on.workloads if w.name == "go-on"][0].build.pgo.opt_in == True
assert_build_unset_renders_nothing = "pgo" not in [w for w in _on.workloads if w.name == "go"][0].build
assert_env_on_collects = all n in ["go", "go-on", "docker"] {"FORGE_PROFILES_PGO" not in _env(_on, n)}
assert_env_off_stops_start_lines = _env(_off, "go")["FORGE_PROFILES_PGO"] == "off" and _env(_off, "docker")["FORGE_PROFILES_PGO"] == "off"
assert_build_on_beats_env_off = "FORGE_PROFILES_PGO" not in _env(_off, "go-on")
