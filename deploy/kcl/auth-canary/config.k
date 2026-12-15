"""
Typed config for the disposable `auth-canary` env (main.k says what it is).

Every value here is non-production: the nonprod Supabase project
(umoxnokojetwkrmttfqj, control-plane deploy/supabase/README.md) and this env's
own managed identity. Nothing names prod Supabase (dash.reliantlabs.io), and
the desktop-sign-in defaults that do are overridden below.
"""

import config_gen
import frontend_config_gen
import ..identity as idn

# The nonprod Supabase project: the rollback side of the dual validator.
SUPABASE_URL = "https://umoxnokojetwkrmttfqj.supabase.co"
SUPABASE_ISSUER = SUPABASE_URL + "/auth/v1"
# PUBLIC publishable key (sb_publishable_*), the same control-plane dev uses.
SUPABASE_PUBLISHABLE_KEY = "sb_publishable_nEGDcVXoilzxvT3uenbs9w_CIvIkphk"

# MCP_OAUTH_ISSUERS (rehearsal step 5): Supabase alone to start. The step edits
# this line to add the identity's issuer, then to the identity alone, and
# deploys each (a deploy renders from the repo: -D is refused there).
# The env's managed identity (cloud identity status auth-canary).
IDENTITY_ISSUER = "https://reliant-auth-canary-21088a.reliantidentity.com"
_mcp_issuers = SUPABASE_ISSUER + "," + IDENTITY_ISSUER

# The `reliant server api` process.
api_server_config: config_gen.ApiServerConfig = {
    # Supabase JWTs (nonprod) beside the managed identity's tokens:
    # forge.IdentityRef fills jwt_issuer and the broker fields from the
    # identity, and the TokenChain routes each token by its iss.
    auth_mode = "supabase"
    jwks_url = SUPABASE_ISSUER + "/.well-known/jwks.json"
    supabase_jwt_issuer = SUPABASE_ISSUER
    supabase_jwt_audience = "authenticated"
    # The desktop sign-in's provider, overriding the prod default.
    auth_provider_url = SUPABASE_URL
    auth_provider_key = SUPABASE_PUBLISHABLE_KEY
    mcp_oauth_issuers = _mcp_issuers
    # Rehearsal step 1 signs synthetic people up on the broker. The identity
    # declares no signup policy (open signup needs identity mail, which the
    # prod control plane has not switched on), so the broker's own switch
    # serves POST /auth/register.
    auth_self_signup = True
    # The platform's router is the one proxy in front of the API.
    trusted_proxy_hops = 1
    handoff_redirects = idn.DESKTOP_HANDOFF_REDIRECTS
    # No profiler listener on a shared node.
    pprof_port = 0
}

cli_config: config_gen.CLIConfig = {}

reliant_config: config_gen.ReliantConfig = {
    runtime = {
        # Prod tier: no dev signer, no dev-only relaxations.
        environment = "prod"
    }
}

daemon_config: config_gen.DaemonConfig = {}
daemon_status_config: config_gen.DaemonStatusConfig = {}
daemon_stop_config: config_gen.DaemonStopConfig = {}
daemon_logs_config: config_gen.DaemonLogsConfig = {}
daemon_register_config: config_gen.DaemonRegisterConfig = {}

database_config: config_gen.DatabaseConfig = {
    database_driver = "postgres"
}

gateway_config: config_gen.GatewayConfig = {}
preview_url_config: config_gen.PreviewURLConfig = {}

# No RELIANT_CONTROL_PLANE_URL: the product control plane is not part of this
# env, so every role takes its self-hosted path.
server_process_config: config_gen.ServerProcessConfig = {
    temporal = {
        host = "127.0.0.1"
        port = 7233
        namespace = "reliant"
    }
    tls = {
        disable = True
    }
    # The hosted pod's root filesystem is read-only; /tmp is its scratch.
    data_dir = "/tmp/data"
    client_versions = {
        enforce = False
        enforce_legacy_unidentified = False
        refuse_unidentified = False
    }
}

worker_config: config_gen.WorkerConfig = {}

reliant_process: config_gen.ReliantProcess = {
    reliant_config = reliant_config
    cli_config = cli_config
    database_config = database_config
    server_process_config = server_process_config
    api_server_config = api_server_config
    daemon_config = daemon_config
    daemon_status_config = daemon_status_config
    daemon_stop_config = daemon_stop_config
    daemon_logs_config = daemon_logs_config
    daemon_register_config = daemon_register_config
    gateway_config = gateway_config
    worker_config = worker_config
    preview_url_config = preview_url_config
}

# AUTH_PROVIDER for the web app: "forge" (the managed identity's broker), or
# "supabase", rehearsal step 6's rollback: edit this line and deploy.
AUTH_PROVIDER = "forge"

reliant_web_config: frontend_config_gen.ReliantWebConfig = {
    # Self-hosted: no product control plane here, so the web app takes its
    # self-hosted paths; sign-in is AUTH_PROVIDER's.
    auth_mode = "self-hosted"
    auth_provider = AUTH_PROVIDER
    supabase_url = SUPABASE_URL
    supabase_anon_key = SUPABASE_PUBLISHABLE_KEY
    otel_endpoint = "/_otel"
    # No second host for this bundle.
    forge_app_host = ""
}
