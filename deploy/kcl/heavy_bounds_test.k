# Exercise the generated schema defaults and the actual environment mapper.
import config_gen

_default = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {}, [])
assert str(_default["RELIANT_HEAVY_CPU_WEIGHT"]) == "0"
assert str(_default["RELIANT_HEAVY_MEMORY_HIGH"]) == ""

_configured = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    heavy_cpu_weight = 17
    heavy_memory_high = "16G"
}, [])
assert str(_configured["RELIANT_HEAVY_CPU_WEIGHT"]) == "17"
assert str(_configured["RELIANT_HEAVY_MEMORY_HIGH"]) == "16G"

_off = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    heavy_cpu_weight = 100
    heavy_memory_high = "off"
}, [])
assert str(_off["RELIANT_HEAVY_CPU_WEIGHT"]) == "100"
assert str(_off["RELIANT_HEAVY_MEMORY_HIGH"]) == "off"

# Aggregate command pressure and the daemon's floor are separate settings.
_memory_default = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {}, [])
assert str(_memory_default["RELIANT_COMMANDS_MEMORY_HIGH"]) == ""
assert str(_memory_default["RELIANT_DAEMON_MEMORY_MIN"]) == ""

_memory_configured = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    commands_memory_high = "24GiB"
    daemon_memory_min = "512MiB"
}, [])
assert str(_memory_configured["RELIANT_COMMANDS_MEMORY_HIGH"]) == "24GiB"
assert str(_memory_configured["RELIANT_DAEMON_MEMORY_MIN"]) == "512MiB"

_memory_off = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    commands_memory_high = "off"
    daemon_memory_min = "off"
}, [])
assert str(_memory_off["RELIANT_COMMANDS_MEMORY_HIGH"]) == "off"
assert str(_memory_off["RELIANT_DAEMON_MEMORY_MIN"]) == "off"

passed = True
