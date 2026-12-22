"""
reliant's `auth-canary` environment: a DISPOSABLE, hosted rehearsal of the
Supabase -> managed identity (Zitadel) sign-in swap, on Reliant Cloud in its
own namespace. Owner approval 2026-12-15 (synthetic users and the nonprod
Supabase project only, budget $100, torn down by 2026-12-29).

    forge env render auth-canary
    forge env deploy auth-canary
    forge obs check auth-canary --wait --json
    forge cloud identity status auth-canary --setup-social
    forge env delete auth-canary --yes        # teardown

WHAT RUNS. Sign-in only: reliant-api-server (the login broker on /auth/* and
every RPC), its migration, and the web app with AUTH_PROVIDER=forge, served
on one origin (/_api/@reliant). The API cannot boot without NATS and Temporal,
which Reliant Cloud does not offer, so each runs in memory as a sidecar of the
API, from its upstream image rebuilt into the org registry (deploy/auth-canary/).
No worker, gateway, daemons or product control plane: chats do not run here.

IDENTITY. deploy/kcl/identity.k on the control plane's shared identity
deployment (forge.OnHosted): password sign-in. Google and GitHub wait on the
prod control plane's identity v2 switch (see _identity). No pass_tokens.
"""

import forge
import forge.workloads as fw
import config_gen
import frontend_config_gen as fcg
import ..workloads as wl
import ..identity as idn
import ..dev_sign_in as dsi
import .config as appcfg

# Shape band: CPU in 125m steps, 4 GiB per vCPU, request = limit.
_size = lambda mcpu: int -> fw.Resources {
    fw.Resources {
        cpuRequestMillicores = forge.mcpu(mcpu)
        cpuLimitMillicores = forge.mcpu(mcpu)
        memoryRequestBytes = forge.mib(mcpu * 4096 // 1000)
        memoryLimitBytes = forge.mib(mcpu * 4096 // 1000)
    }
}

# Disposable: deleted with the env, the smallest volume. Synthetic data only.
_db = forge.ManagedDatabase {
    name = "reliant"
    runtime = forge.OnHosted {}
    spec = {storageGiB = 1, deletionPolicy = "delete"}
    # No dashboards, alerts or runbooks for a database that lives two weeks:
    # its default telemetry would add them to the whole project's spec.
    default_telemetry = False
}

# What a hosted pod refuses (volumes, priorityClassName) and peers this env
# does not run (release_dependencies on the worker and gateway).
_hosted_only = {
    release_dependencies = Undefined
    volumes = Undefined
    priorityClassName = Undefined
}

_env = lambda w: fw.Workload -> {str:} {
    _cfg = config_gen.workloadEnvMap(appcfg.reliant_process, w)
    {**_cfg, **(w.env or {})}
}

_migrate = wl.migrate | _hosted_only | {
    image = "reliant"
    resources = _size(125)
    before = ["reliant-api-server"]
    env = {DATABASE_URL = forge.DatabaseRef {name = _db.name}}
    runtime = forge.OnHosted {}
}

# NATS and the Temporal dev server run as native SIDECARS of the API, which
# dials them on 127.0.0.1: a hosted namespace denies egress between workloads (only DNS,
# the public internet, its databases and key-value stores are allowed), so a
# sibling workload is unreachable. The images are deploy/auth-canary/*.Dockerfile,
# pushed to the org registry by release canary-20261215b and pinned by digest.
# They listen on 0.0.0.0 because the kubelet's TCP probe dials the pod IP;
# their ports are not declared, so the pod's ingress policy admits no one.
_REGISTRY = "registry.reliantapi.com/55949942-3ee9-4cfc-bb7c-817bdba75186/reliant"

_nats = fw.Container {
    name = "nats"
    image = _REGISTRY + "/canary-nats@sha256:405a07ea00a3afe84e4d3407fce5392644784dd960ce77697067814b6093aad9"
    args = ["--jetstream", "--store_dir", "/tmp/jetstream", "--addr", "0.0.0.0", "--port", "4222"]
    native = True
    probes = fw.Probes {tcp = True, port = 4222}
    resources = _size(125)
}

_temporal = fw.Container {
    name = "temporal"
    image = _REGISTRY + "/canary-temporal@sha256:190029862d978261e4b8838956a96125a8b8fba738af699d8b3fc3413472546d"
    args = ["server", "start-dev", "--ip", "0.0.0.0", "--port", "7233", "--headless", "--namespace", "reliant", "--log-level", "warn"]
    native = True
    probes = fw.Probes {tcp = True, port = 7233, initialDelaySeconds = 5}
    resources = _size(250)
}

_api = wl.api_server | _hosted_only | {
    image = "reliant"
    resources = _size(250)
    sidecars = [_nats, _temporal]
    env = {
        DATABASE_URL = forge.DatabaseRef {name = _db.name}
        NATS_URL = "nats://127.0.0.1:4222"
        RELIANT_VAULT_KEY = forge.ManagedSecret {name = "RELIANT_VAULT_KEY"}
        AUTH_API_KEY = forge.ManagedSecret {name = "AUTH_API_KEY"}
        PUBLIC_URL = forge.WorkloadURL {workload = "web"}
    }
    runtime = forge.OnHosted {}
}
_api = _api | {env = _env(_api)}

_web = forge.Frontend {
    name = "web"
    type = "vite"
    path = "frontends/web"
    dev_runner = "pnpm"
    public_dir = "dist"
    asset_dir = "assets"
    image = "web"
    runtime_config = fcg.reliantWebConfigRuntime(appcfg.reliant_web_config)
    # forge mode calls reliant-api at /_api/@reliant on this origin.
    apis = {reliant = forge.WorkloadURL {workload = "reliant-api-server"}}
    runtime = forge.OnHosted {}
}

# Password plus Google and GitHub sign-in (rehearsal step 2), admitted once the
# prod control plane routes the broker's /v2/idp_intents (control-plane#5106).
# The OAuth clients are THROWAWAY ones registered for this env's issuer
# callback (`forge cloud identity status auth-canary --setup-social`); their ids
# and secrets are names in this env's store, set by a person. Open signup, so a
# first social sign-in creates its account. No pass_tokens.
# The names start RELIANT_IDENTITY_ only because prod's identity-reconciler may
# read nothing else in a tenant's scope (OpenBao policy in control-plane
# deploy/openbao/bootstrap.sh): any other name fails with "key vault denied".
_identity = idn.for_env("auth-canary", forge.OnHosted {}) | {
    signup = "open"
    social = [
        forge.IdentityGoogle {
            client_id = forge.ManagedSecret {name = "RELIANT_IDENTITY_CANARY_GOOGLE_CLIENT_ID"}
            client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_CANARY_GOOGLE_CLIENT_SECRET"}
        }
        forge.IdentityGitHub {
            client_id = forge.ManagedSecret {name = "RELIANT_IDENTITY_CANARY_GITHUB_CLIENT_ID"}
            client_secret = forge.ManagedSecret {name = "RELIANT_IDENTITY_CANARY_GITHUB_CLIENT_SECRET"}
        }
    ]
}

output = forge.render(dsi.only_in_dev("auth-canary", forge.Bundle {
    project = "reliant"
    env = "auth-canary"
    control_plane = forge.ControlPlane {}
    databases = [_db]
    workloads = [_migrate, _api]
    frontends = [_web]
    identity = _identity
    secret_provider = forge.HostedSecrets {}
    # A rehearsal env sees a few synthetic requests a minute, never forge's
    # default 50 per window: judge on what it gets.
    release_health = forge.ReleaseHealth {min_requests = 10}
}))
