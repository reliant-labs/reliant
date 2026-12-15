# Tests this repository's typed projection, not hosted production.
import frontend_config_gen

runbooks_default = frontend_config_gen.reliantWebConfigRuntime(frontend_config_gen.ReliantWebConfig {})
runbooks_enabled = frontend_config_gen.reliantWebConfigRuntime(frontend_config_gen.ReliantWebConfig {
    runbooks_ui = "true"
})
