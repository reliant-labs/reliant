# Fixture for cmd/reliant/cmd TestTaskLoadsCLIConfigThroughKCL: task workloads
# use the shared deployment selector to receive their CLI connection settings.
# Not an environment: there is no main.k here, and nothing imports this file.

import config_gen

_process = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    cli_config = config_gen.CLIConfig {
        connection.server_url = "https://api.example.test"
        connection.gateway_url = "https://gateway.example.test"
    }
}

_argv = ["reliant", "task", "list"]

task_list = config_gen.reliantProcessEnvMap(_process, _argv, [])

missing_cli_config = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
}, _argv, [])

default_cli_config = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    cli_config = config_gen.CLIConfig {}
}, _argv, [])
