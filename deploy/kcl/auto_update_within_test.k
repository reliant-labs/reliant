# The auto-update install bound through the generated schema default and the
# actual environment mapper every deployed daemon is rendered with.
import config_gen

_default = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {}, [])
assert str(_default["RELIANT_DAEMON_AUTO_UPDATE_WITHIN"]) == "30m", "default: ${str(_default['RELIANT_DAEMON_AUTO_UPDATE_WITHIN'])}"

_off = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    auto_update_within = "0"
}, [])
assert str(_off["RELIANT_DAEMON_AUTO_UPDATE_WITHIN"]) == "0", "explicit 0: ${str(_off['RELIANT_DAEMON_AUTO_UPDATE_WITHIN'])}"

_custom = config_gen.daemonConfigEnvMap(config_gen.DaemonConfig {
    auto_update_within = "2h"
}, [])
assert str(_custom["RELIANT_DAEMON_AUTO_UPDATE_WITHIN"]) == "2h", "custom: ${str(_custom['RELIANT_DAEMON_AUTO_UPDATE_WITHIN'])}"

passed = True
