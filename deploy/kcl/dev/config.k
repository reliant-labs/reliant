import kcl_plugin.forge as plugin
# Per-environment app config VALUES for reliant's own dev stack (user-owned —
# edit here). One typed instance per binary subcommand, each carrying only the
# values THAT process reads; the schemas and env projections are generated
# from proto/reliant/config/v1 (config_gen.k). Only fields this env pins are
# set — every other field inherits its schema default.
#
# The infrastructure DSNs (DATABASE_URL, NATS_URL) are credentials in the
# schema, so they are not set here: main.k composes them from this machine's
# ports and they override the secret reference. RELIANT_VAULT_KEY and
# AUTH_API_KEY come from secrets/dev.yaml, which `forge env up dev` generates.

import config_gen
import .ports
import ..identity as idn

_web_origin = "http://localhost:${ports.web}"

# The `reliant server api` process.
api_server_config: config_gen.ApiServerConfig = {
    grpc_port = ports.api
    health_port = ports.api_health
    pprof_port = ports.api_pprof
    bind_address = "127.0.0.1"
    cors_allowed_origins = _web_origin
    # One shared bearer key: there is no identity provider in this stack.
    auth_mode = "apikey"
    auth_api_key = config_gen.ConfigSecretRef {name = "reliant-secrets", key = "AUTH_API_KEY"}
    # Keep Electron's loopback and allow only the exact iOS/Android dev callback.
    handoff_redirects = idn.DESKTOP_HANDOFF_REDIRECTS + ",com.reliant.mobile:/auth/handoff/callback"
}

# Every process at or below `reliant auth`, `reliant daemon`, `reliant project`, `reliant trigger`, `reliant workflow`.
cli_config: config_gen.CLIConfig = {
}

# Every `reliant` process (the binary's root config).
reliant_config: config_gen.ReliantConfig = {
    runtime = {
        # On a line of its own: `forge db seed apply|reset` and `forge db
        # reset` confirm an env is development by reading
        # `environment = "dev"` at the start of a line in this file, and
        # refuse (fail closed) when they cannot find it.
        environment = "dev"
    }
}

# The `reliant daemon start` process.
daemon_config: config_gen.DaemonConfig = {
}

# The `reliant daemon status` process.
daemon_status_config: config_gen.DaemonStatusConfig = {
}

# The `reliant daemon stop` process.
daemon_stop_config: config_gen.DaemonStopConfig = {
}

# The `reliant daemon logs` process.
daemon_logs_config: config_gen.DaemonLogsConfig = {
}

# The `reliant daemon register` process.
daemon_register_config: config_gen.DaemonRegisterConfig = {
}

# Every process at or below `reliant server`, `reliant db migrate`.
database_config: config_gen.DatabaseConfig = {
    database_driver = "postgres"
}

# The `reliant server gateway` process.
gateway_config: config_gen.GatewayConfig = {
    daemon_port = ports.gateway
    health_port = ports.gateway_health
    preview_tunnel_port = ports.gateway_preview_tunnel
    bind_address = "127.0.0.1"
}

# The `reliant preview-url` process.
preview_url_config: config_gen.PreviewURLConfig = {
}

# Every process at or below `reliant server`. control_plane is left unset:
# with no RELIANT_CONTROL_PLANE_URL every role takes its self-hosted path
# (control_plane_config.proto).
server_process_config: config_gen.ServerProcessConfig = {
    temporal = {
        host = "127.0.0.1"
        port = ports.temporal
        namespace = "reliant"
    }
    tls = {
        disable = True
    }
    # Logs and certs, under the checkout's gitignored .forge/.
    data_dir = ".forge/data/dev"
    # A developer's machine: fetch and model endpoints may reach localhost and
    # the LAN (an Ollama on the host). Every other env leaves this off.
    network = {
        allow_private_egress = True
    }
    # No client floors in dev: every build, however old, is served, and
    # nothing is refused (client_version_config.proto).
    client_versions = {
        enforce = False
        enforce_legacy_unidentified = False
        refuse_unidentified = False
    }
}

# The `reliant server worker` process.
worker_config: config_gen.WorkerConfig = {
    health_port = ports.worker_health
    pprof_port = ports.worker_pprof
}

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

# ── Frontend runtime config (PUBLIC — served to the browser) ──────────
# Projected into each frontend's config.js. These values reach the browser
# at RUNTIME, not baked into the bundle, so one built bundle can be
# promoted between environments.
import frontend_config_gen

reliant_web_config: frontend_config_gen.ReliantWebConfig = {
    api_url = "http://localhost:" + str(plugin.resolve_port("reliant-dev-api", 8085))
    # Browser telemetry goes to the dev server's own origin; vite.config.ts's
    # /_otel entry forwards it to wherever `forge env up` decided this stack's
    # telemetry goes (main.k, TELEMETRY), or drops it when that is nowhere.
    otel_endpoint = "/_otel"
    # What the onboarding's `reliant daemon start` command dials.
    gateway_url = "http://localhost:${ports.gateway}"
    # A plain-http local stack.
    disable_tls = "true"
    app_url = _web_origin
    # The dev MinIO the GTM assets bucket is on (main.k): its S3 API is the
    # origin presigned URLs name. Loopback, so a built bundle allows it
    # anyway; stated so dev exercises the key prod sets.
    gtm_assets_origin = "http://localhost:${ports.minio}"
}

mobile_config: frontend_config_gen.MobileConfig = {
    api_url = "http://localhost:" + str(plugin.resolve_port("reliant-dev-api", 8085))
}
