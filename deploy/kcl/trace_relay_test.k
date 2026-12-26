# Exercise the deployed daemon environment mapping, not just the decoded flag.
import config_gen

_default = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {}, [])
assert str(_default["RELIANT_DAEMON_NO_TRACE_RELAY"]) == "false"

_off = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    no_trace_relay = True
}, [])
assert str(_off["RELIANT_DAEMON_NO_TRACE_RELAY"]) == "true"

_on = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    no_trace_relay = False
}, [])
assert str(_on["RELIANT_DAEMON_NO_TRACE_RELAY"]) == "false"

passed = True
