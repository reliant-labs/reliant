# Fixture for cmd/reliant/cmd TestNotificationSettingsReachTheAPIServer: the API
# server's env as a deployment projects it, once at the schema defaults, once
# with sending stopped and the app's address changed. It goes through the same
# config_gen.workloadEnvMap and workloads.api_server binding every env uses, so
# a default that flips, an env-map entry that drops, or a variable leaving the
# api root's reach fails the test.
#
# Not an environment: there is no main.k here, and nothing imports this file.

import config_gen
import workloads
import dev.config as devcfg

_process = lambda api: config_gen.ApiServerConfig -> config_gen.ReliantProcess {
    config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
        server_process_config = config_gen.ServerProcessConfig {}
        database_config = config_gen.DatabaseConfig {}
        api_server_config = api
    }
}

# The schema defaults. prod's ApiServerConfig is composed by control-plane's
# lib/reliant_process.k, which sets no notifications field, so it takes these.
notifications_default = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {}), workloads.api_server)

# Sending stopped, and links to another address.
notifications_set = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {notifications = {enabled = False, app_url = "https://app.example.test"}}), workloads.api_server)

# As this repo's dev env renders it.
dev_api = config_gen.workloadEnvMap(devcfg.reliant_process, workloads.api_server)
