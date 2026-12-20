# Fixture for TestSecretLoadsCLIConfigThroughKCL: exercise the deployment
# selector, including defaults and opt-in secret references.
# Not an environment: there is no main.k here.

import config_gen

_argv = ["reliant", "secret", "list"]
_process = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    cli_config = config_gen.CLIConfig {
        connection.server_url = "https://api.example.test"
        connection.gateway_url = "https://gateway.example.test"
        connection.token = config_gen.ConfigSecretRef {
            name = "cli-credentials"
            key = "access-token"
        }
    }
}

cases = {
    explicit = config_gen.reliantProcessEnvMap(_process, _argv, [])
    with_token = config_gen.reliantProcessEnvMap(_process, _argv, ["RELIANT_TOKEN"])
    missing_cli_config = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
    }, _argv, [])
    default_cli_config = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
        cli_config = config_gen.CLIConfig {}
    }, _argv, [])
    outside_subtrees = config_gen.reliantProcessEnvMap(_process, ["reliant", "version"], [])
}
