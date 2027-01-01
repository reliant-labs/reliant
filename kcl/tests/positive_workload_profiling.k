"""
Positive test — a workload's `profiling` override renders the variables
forge/pkg/observe reads.

  * unset: nothing is rendered, so the runtime's defaults apply (CPU every 5
    minutes, the live heap and goroutines every two hours, both also at once
    past 80% of the memory limit);
  * declared: FORGE_PROFILES lists the selected types in the runtime's
    order and FORGE_PROFILES_HEAP_INTERVAL carries the cadence, on every
    runtime that runs a process (cluster, host, hosted);
  * goroutine is on by default, so a declared override keeps it;
  * goroutine_interval renders FORGE_PROFILES_GOROUTINE_INTERVAL only when
    set (unset follows heap_interval in the runtime); the own env wins;
  * memory_pressure_percent renders FORGE_PROFILES_MEMORY_PRESSURE only when
    set, 0 as "off";
  * every type off renders "none";
  * a key the workload's own env sets wins, the other is still derived;
  * a tool runs no process, so it gets nothing.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_on_cluster = forge.OnCluster {target = _k3d}
_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [
        fw.Workload {name = "plain", image = "localhost:5050/demo", build = _go, args = ["a"], runtime = _on_cluster}
        fw.Workload {name = "defaults", image = "localhost:5050/demo", build = _go, args = ["b"], profiling = fw.Profiling {}, runtime = _on_cluster}
        fw.Workload {name = "debugging", image = "localhost:5050/demo", build = _go, args = ["c"], profiling = forge.Profiling {alloc = True, goroutine = True, mutex = True, block = True, heap_interval = "1m"}, runtime = _on_cluster}
        fw.Workload {name = "silent", image = "localhost:5050/demo", build = _go, args = ["d"], profiling = forge.Profiling {cpu = False, heap = False, goroutine = False}, runtime = _on_cluster}
        fw.Workload {name = "own-env", image = "localhost:5050/demo", build = _go, args = ["e"], env = {FORGE_PROFILES = "cpu"}, profiling = forge.Profiling {heap_interval = "2h"}, runtime = _on_cluster}
        fw.Workload {name = "local", build = _go, args = ["f"], profiling = forge.Profiling {cpu = False, alloc = True}, runtime = forge.OnHost {}}
        fw.Workload {name = "hosted", image = "ghcr.io/acme/demo", build = _go, ports = [fw.Port {name = "http", port = 8080, expose = True}], profiling = forge.Profiling {goroutine = True}, runtime = forge.OnHosted {}}
        fw.Workload {name = "pressure", image = "localhost:5050/demo", build = _go, args = ["g"], profiling = forge.Profiling {memory_pressure_percent = 90}, runtime = _on_cluster}
        fw.Workload {name = "no-pressure", image = "localhost:5050/demo", build = _go, args = ["h"], profiling = forge.Profiling {memory_pressure_percent = 0}, runtime = _on_cluster}
        fw.Workload {name = "own-pressure", image = "localhost:5050/demo", build = _go, args = ["i"], env = {FORGE_PROFILES_MEMORY_PRESSURE = "0.7"}, profiling = forge.Profiling {memory_pressure_percent = 90}, runtime = _on_cluster}
        fw.Workload {name = "goroutines", image = "localhost:5050/demo", build = _go, args = ["j"], profiling = forge.Profiling {goroutine_interval = "5m"}, runtime = _on_cluster}
        fw.Workload {name = "own-goroutines", image = "localhost:5050/demo", build = _go, args = ["k"], env = {FORGE_PROFILES_GOROUTINE_INTERVAL = "10m"}, profiling = forge.Profiling {goroutine_interval = "5m"}, runtime = _on_cluster}
        fw.Workload {name = "cli", kind = "tool", build = _go, image = "localhost:5050/demo", args = ["admin"], profiling = forge.Profiling {alloc = True}, runtime = _on_cluster}
    ]
})

_envof = lambda n: str -> {str:} {
    {e.name: e.value for e in ([w for w in output.workloads if w.name == n][0].spec.env or []) if "value" in e}
}

assert_unset_renders_nothing = "FORGE_PROFILES" not in _envof("plain") and "FORGE_PROFILES_HEAP_INTERVAL" not in _envof("plain") and "FORGE_PROFILES_MEMORY_PRESSURE" not in _envof("plain")
assert_declared_defaults = _envof("defaults")["FORGE_PROFILES"] == "cpu,heap,goroutine" and _envof("defaults")["FORGE_PROFILES_HEAP_INTERVAL"] == "2h" and "FORGE_PROFILES_MEMORY_PRESSURE" not in _envof("defaults")
assert_goroutine_interval_unset = "FORGE_PROFILES_GOROUTINE_INTERVAL" not in _envof("plain") and "FORGE_PROFILES_GOROUTINE_INTERVAL" not in _envof("defaults")
assert_goroutine_interval = _envof("goroutines")["FORGE_PROFILES_GOROUTINE_INTERVAL"] == "5m" and _envof("goroutines")["FORGE_PROFILES"] == "cpu,heap,goroutine"
assert_own_goroutine_interval_wins = _envof("own-goroutines")["FORGE_PROFILES_GOROUTINE_INTERVAL"] == "10m"
assert_memory_pressure = _envof("pressure")["FORGE_PROFILES_MEMORY_PRESSURE"] == "90%"
assert_memory_pressure_off = _envof("no-pressure")["FORGE_PROFILES_MEMORY_PRESSURE"] == "off"
assert_own_memory_pressure_wins = _envof("own-pressure")["FORGE_PROFILES_MEMORY_PRESSURE"] == "0.7"
assert_every_type = _envof("debugging")["FORGE_PROFILES"] == "cpu,heap,alloc,goroutine,mutex,block" and _envof("debugging")["FORGE_PROFILES_HEAP_INTERVAL"] == "1m"
assert_all_off_is_none = _envof("silent")["FORGE_PROFILES"] == "none"
assert_own_env_wins = _envof("own-env")["FORGE_PROFILES"] == "cpu" and _envof("own-env")["FORGE_PROFILES_HEAP_INTERVAL"] == "2h"
assert_host = _envof("local")["FORGE_PROFILES"] == "heap,alloc,goroutine"
assert_hosted = _envof("hosted")["FORGE_PROFILES"] == "cpu,heap,goroutine"
assert_tool_gets_nothing = "FORGE_PROFILES" not in _envof("cli")
