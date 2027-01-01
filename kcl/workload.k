"""
Forge KCL — the ONE workload declaration (ADR 0002), and the runtimes it
binds to.

    fw.Workload  (== forge.Workload)   everything that runs
    forge.OnHost | forge.OnCompose | forge.OnCluster | forge.OnHosted | forge.BuildOnly
    | forge.OnExternal
                                       where it runs, chosen per workload

A workload is declared ONCE (deploy/kcl/workloads.k) and every env binds it
to a runtime with the same `|` it uses for any other refinement:

    wl.api | {runtime = forge.OnCluster {target = _k3d}}

Every workload in an env states its own runtime; there is no env-level
default, and an unbound workload is a render error naming it. Its runtime-independent
facts (command, args, ports, env, probes, build) are never re-stated per
runtime: the host argv is derived in Go from `build` + `args`, and the
cluster image from the build output.

ONE FIELD VOCABULARY: THE GENERATED ONE
=======================================
The wire contract is pkg/deploy/v1alpha1.WorkloadSpec, and its KCL mirror
`tiers.Workload` is GENERATED (kcl/tiers/tiers_gen.k). This schema uses the
generated field NAMES (camelCase, the JSON the wire carries) and the
generated field TYPES (`tiers.Port`, `tiers.Probes`, `tiers.Resources`,
`tiers.PolicyRule`, `tiers.Container`, ...), so an author writes exactly
the vocabulary a Workload CR carries, and a `fw.Port` IS a `tiers.Port`.

Why it restates the fields instead of inheriting `tiers.Workload`. Three
authoring fields differ from the wire in TYPE, not only in presence, and
KCL refuses to change a field's type in a subschema ("can't change schema
field type of 'env'"):

  * `env` is a MAP `{name: value | reference}`, not the wire's
    `[EnvVar]` list. A map cannot hold two of a name, so the duplicate-env
    footgun (a Deployment kubectl refuses) is unrepresentable, and a
    per-env override is plain `|`. The lowering projects it to the list.
  * `image` is OPTIONAL. The wire requires one, but for a forge-built
    workload the lowering derives it from the build output and the env's
    registry, tag and digests; the author never writes a registry.
  * `probes` may be absent and still end up explicit: the lowering writes
    the default (`_default_probes`) into the spec.

Embedding a `spec: tiers.Workload` instead would make every author write
`spec = {...}` and break the flat `wl.api | {replicas = 3}` refinement that
envs already use. So the fields are stated here with the generated types,
and `TestAuthoringWorkloadCoversSpec` (internal/codegen) fails when the
generated spec gains a field this schema does not carry, so the two
cannot drift.

The lowering (kcl/render.k `_lower`) builds a `tiers.Workload` from this
value and runs the generated `workload_json` on it, so the spec JSON is the
generated projection byte for byte, and every generated field check runs.
"""

import regex
import .tiers
import .lib.annotations as annotations_lib
import .lib.capabilities as caps

# The BROADCAST entry for `Workload.before` (v1alpha1.BeforeAll).
BEFORE_ALL: str = "*"

# ---------------------------------------------------------------------------
# Env references: the values of `Workload.env` that are not a literal.
#
# Each IS the generated wire type of its channel (so its field checks run),
# under an author-facing name. The lowering picks the channel by type.
# ---------------------------------------------------------------------------

schema SecretRef(tiers.SecretKeyRef):
    """One key of a Kubernetes Secret: `secretRef` on the wire.

        env = {DATABASE_URL = forge.SecretRef {name = "db", key = "url"}}

    `optional = True` lets the pod start when the Secret or the key is
    absent, and exempts it from forge's secret pre-flights while absent. A
    PRESENT Secret is still read: the deploy pre-flight warns when it lacks
    the key, and a version-pinned ExternalSecret writing it rolls the pod
    when its pin moves, as for a required reference. Full profile only: a hosted workload
    reads credentials through `forge.ManagedSecret`.

    `store_key` is set by config codegen, never by hand. It names the value
    in the env's secret STORE that this Secret key is rendered from, so a
    config credential that binds to a HOSTED workload lowers to
    `managedSecret {name = store_key}` instead: the same declaration reads
    the same stored value on every runtime.
    """
    store_key?: str

schema ConfigMapRef(tiers.ConfigMapKeyRef):
    """One key of a ConfigMap in the workload's namespace: `configMapRef`
    on the wire. Full profile only."""

schema FieldRef:
    """A pod field through the Downward API ("metadata.name",
    "status.podIP"): `fieldRef` on the wire. Full profile only."""
    path: str

    check:
        len(path) >= 1 and len(path) <= 253, "FieldRef.path must be 1..253 characters (e.g. 'metadata.name')"

schema ManagedSecret(tiers.ManagedSecretRef):
    """A value in the environment's secret store, by name:
    `managedSecret` on the wire. The runtime materializes it (hosted: the
    control plane; cluster: forge; host: `forge env up` hands the process
    the store's value). A compose container's environment is the compose
    file's: every store value is in the compose process env under its store
    name, for the file to read as `${NAME}`. `optional = True` lets the
    workload start without it."""

schema DatabaseRef(tiers.DatabaseRef):
    """A credential of a `forge.ManagedDatabase` in this env:
    `databaseRef` on the wire. `key` defaults to the connection URI.
    `pooled = True` reads the database's pooler (its `spec.pooler`) instead
    of the database itself: the same role and password, the pooler's host
    (`<name>-pooler-rw`). Hosted only for now; a cluster deploy refuses it."""

schema IdentityRef:
    """One output of this env's `forge.ManagedIdentity`, as an env value:

        env = {JWT_ISSUER = forge.IdentityRef {output = "issuer"}}

    You rarely write it. Declaring `Bundle.identity` fills each consumer's
    typed config (jwt_issuer, jwt_audience, oidc_client_id, ...) with
    IdentityRefs by itself; this is the primitive that does it, and the way to
    hand a workload an output the projection does not (a second issuer, say).

    `output` is one of issuer, audience, scopes, idp_base, jwks, client_id,
    redirect_uri, login_uri, broker_token, roles_claim, login_policy. The
    four client_id, redirect_uri, login_uri and broker_token belong to an
    APPLICATION, named by `application` (empty = the consuming workload's
    own). `login_policy` (the versioned LOGIN_POLICY document the sign-in
    broker enforces) is OPTIONAL: it is absent until the control plane
    delivers it, and only an identity that declares methods, signup or social
    has one.

    What it lowers to depends on where the referrer runs: a hosted workload
    reads a reserved managed secret, a cluster workload a key of the Secret
    the control plane delivers (`forge-identity-<name>`), a host process the
    env's secret store. The control plane is the only writer of all three.

    `identity` names the `forge.ManagedIdentity` to read from, for an env
    that declares several (`Bundle.identities`). Empty is accepted only while
    the env declares exactly one; with several it is ambiguous, and the
    render says which names to choose from.
    """
    output: str
    application: str = ""
    identity: str = ""

    check:
        output in ["issuer", "audience", "scopes", "idp_base", "jwks", "client_id", "redirect_uri", "login_uri", "broker_token", "roles_claim", "login_policy"], \
            "IdentityRef.output '${output}' must be one of issuer, audience, scopes, idp_base, jwks, client_id, redirect_uri, login_uri, broker_token, roles_claim, login_policy"

schema BucketRef:
    """One connection fact of a `forge.Bucket` in this env, as an env value:

        env = {UPLOADS_BUCKET = forge.BucketRef {name = "uploads", key = "bucket"}}

    You rarely write one by hand: `forge.bucket_env("UPLOADS", "uploads")`
    returns all seven (UPLOADS_ENDPOINT, UPLOADS_PUBLIC_ENDPOINT,
    UPLOADS_REGION, UPLOADS_BUCKET, UPLOADS_ACCESS_KEY_ID,
    UPLOADS_SECRET_ACCESS_KEY, UPLOADS_PATH_STYLE), the fields of
    forge/pkg/blobstore's S3Config.

    `key` is one of endpoint, public_endpoint, region, bucket, access_key_id,
    secret_access_key, path_style. What it lowers to depends on the bucket's
    runtime and on where the referrer runs: a literal for a dev MinIO (the
    endpoint through the cluster's host gateway for a pod, localhost for a
    host process), and for a forge.BucketOnS3 its declared values, the two
    credentials as the SecretRef / ManagedSecret it names.
    """
    name: str
    key: str = "bucket"

    check:
        key in BUCKET_REF_KEYS, "BucketRef.key '${key}' must be one of ${BUCKET_REF_KEYS}"

# The connection facts a forge.BucketRef can name, in the order
# forge.bucket_env emits them.
BUCKET_REF_KEYS: [str] = ["endpoint", "public_endpoint", "region", "bucket", "access_key_id", "secret_access_key", "path_style"]

schema LLMRef:
    """One connection fact of the env's `forge.LLM`, as an env value:

        env = {OPENAI_API_KEY = forge.LLMRef {key = "api_key"}}

    You rarely write one by hand: `forge.llm_env()` returns all six
    (RELIANT_LLM_BASE_URL, RELIANT_LLM_API_KEY, OPENAI_BASE_URL,
    OPENAI_API_KEY, ANTHROPIC_BASE_URL, ANTHROPIC_API_KEY), the variables the
    OpenAI and Anthropic SDKs read by themselves.

    `key` is one of base_url (the gateway's root, what an Anthropic client
    takes), openai_base_url (the root plus /v1, what an OpenAI client takes)
    and api_key. On forge.OnHosted the platform fills the variable, so there
    it must sit under its canonical name (LLM_ENV_KEYS); on a
    forge.LLMEndpoint it lowers to the declared URL or credential.
    """
    key: str

    check:
        key in LLM_REF_KEYS, "LLMRef.key '${key}' must be one of ${LLM_REF_KEYS}"

# The connection facts a forge.LLMRef can name.
LLM_REF_KEYS: [str] = ["base_url", "openai_base_url", "api_key"]

# The canonical variables of forge.llm_env(), each with the fact it holds. On
# Reliant Cloud these NAMES are the contract: the platform fills each one a
# hosted workload declares blank, so an LLMRef on OnHosted is legal only here.
LLM_ENV_KEYS: {str:str} = {
    RELIANT_LLM_BASE_URL = "base_url"
    RELIANT_LLM_API_KEY = "api_key"
    OPENAI_BASE_URL = "openai_base_url"
    OPENAI_API_KEY = "api_key"
    ANTHROPIC_BASE_URL = "base_url"
    ANTHROPIC_API_KEY = "api_key"
}

schema EmailRef:
    """One connection fact of a `forge.Email` in this env, as an env value:

        env = {MAIL_FROM = forge.EmailRef {name = "mail", key = "from"}}

    You rarely write one by hand: `forge.email_env("MAIL", "mail")` returns
    all eight (MAIL_SMTP_HOST, MAIL_SMTP_PORT, MAIL_SMTP_TLS,
    MAIL_SMTP_USERNAME, MAIL_SMTP_PASSWORD, MAIL_FROM, MAIL_FROM_DOMAIN,
    MAIL_API_URL).

    `key` is one of EMAIL_REF_KEYS. What it lowers to depends on where the
    Email is delivered and where the referrer runs: literals for the env's
    Mailpit (a host process only), and for a forge.EmailOnSMTP its declared
    values, the credentials as the literal or reference it declares.
    """
    name: str
    key: str

    check:
        key in EMAIL_REF_KEYS, "EmailRef.key '${key}' must be one of ${EMAIL_REF_KEYS}"

# The connection facts a forge.EmailRef can name, in the order
# forge.email_env emits them. The variable names they make are the contract
# an app reads in every env, so a key is only ever added.
EMAIL_REF_KEYS: [str] = ["smtp_host", "smtp_port", "smtp_tls", "smtp_username", "smtp_password", "from", "from_domain", "api_url"]

schema KeyValueStoreRef(tiers.KeyValueStoreRef):
    """One connection fact of a `forge.KeyValueStore` in this env, as an env
    value:

        env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}

    You rarely write one by hand: `forge.key_value_store_env("REDIS",
    "queue")` returns all five (REDIS_URL, REDIS_HOST, REDIS_PORT,
    REDIS_USERNAME, REDIS_PASSWORD).

    `key` is one of KEY_VALUE_STORE_REF_KEYS and defaults to `url`, the
    `redis://` URL every Redis-protocol client (Sidekiq, BullMQ, Celery,
    go-redis, ioredis, redis-py) takes whole. What it lowers to depends on
    where the store runs and where the referrer runs: literals for the dev
    compose Valkey, the declared reference for a forge.KeyValueStoreExternal,
    and `keyValueStoreRef` on the wire (the store's credential Secret,
    `forge-kvs-<name>`) for a store forge or the platform runs.
    """

# The connection facts a forge.KeyValueStoreRef can name, in the order
# forge.key_value_store_env emits them. The variable names they make are the
# contract an app reads in every env, so a key is only ever added.
KEY_VALUE_STORE_REF_KEYS: [str] = ["url", "host", "port", "username", "password"]

type EnvValue = str | SecretRef | ConfigMapRef | FieldRef | ManagedSecret | DatabaseRef | WorkloadURL | IdentityRef | BucketRef | LLMRef | EmailRef | KeyValueStoreRef

# ---------------------------------------------------------------------------
# Runtimes. The `type` discriminator is what the JSON contract dispatches on
# (output.workloads[].runtime.type), so it is stated on each member.
# ---------------------------------------------------------------------------

schema OnHost:
    """A local process `forge env up` launches (ADR 0002 §2).

    The argv is DERIVED in Go (hostlaunch.BuildCmd) from the runner, the
    workload's `build` and its `args` — there is no command here:

      * go-run — `go run <build.flags> <build.cmd> <args>`
      * binary — `./bin/<output_name> <args>`
      * delve  — `dlv exec --headless … ./bin/<output_name> -- <args>`
      * air    — `air -c <air_config>`; the air config owns the argv, and
                 gets build.flags in $FORGE_GO_BUILD_FLAGS.
      go-run and air also link without DWARF (-ldflags=-w) unless
      FORGE_DEV_DWARF=1.

    A workload with an explicit `command` runs `command + args` verbatim
    (a sibling repo's binary, a third-party tool). Env comes from the
    workload's `env`, the same as on every runtime. A command whose first
    element is `forge` runs the forge binary running `forge env up` (however
    it was invoked), never whichever `forge` is first on PATH: a forge
    process reading what this forge rendered must be the same build.

    `listen_ports` are the TCP ports the process itself BINDS: the
    port-conflict pre-flight and the readiness gate check exactly these,
    and a `forge.WorkloadURL` to this workload resolves to the first one.
    An explicitly EMPTY list means "binds nothing" (a desktop app) and is
    different from unset (fall back to the workload's `ports`).
    """
    type: "host" = "host"
    runner: str = "go-run"
    air_config?: str
    # Working directory for the process. Relative paths resolve against the
    # project root. For a cross-repo binary whose runner config resolves
    # relative to a sibling repo. Default: the project root.
    working_dir?: str
    listen_ports?: [int]
    # env up only: wait for these host workloads / frontend dev servers before
    # launching this workload. Names must be selected together by --target.
    # An empty list preserves the usual host-then-frontend startup order.
    startup_after: [str] = []
    delve_port: int = 2345

    check:
        runner in ["go-run", "air", "binary", "delve"], \
            "OnHost.runner must be 'go-run' | 'air' | 'binary' | 'delve' — got '${runner}'"
        air_config == Undefined or runner == "air", \
            "OnHost.air_config is only valid when runner = 'air'"
        delve_port > 0 and delve_port < 65536, "OnHost.delve_port must be 1..65535"
        listen_ports == Undefined or all p in listen_ports { p > 0 and p < 65536 }, \
            "OnHost.listen_ports entries must be 1..65535"

schema OnCompose:
    """A docker-compose service. Compose owns the container definition
    (image, healthcheck, ports, scale); the workload contributes its name,
    this block, and its literal env, which is merged into `env` below.

    `env` is the compose PROCESS environment — what the compose file's own
    `${VAR}` references interpolate from (an `env_file` only reaches
    containers). It is what lets a port be declared once in KCL and reach
    the file. KCL values WIN over the inherited shell: a shell override
    would move the container while every other reference stayed put.

    `wait` (default) gates on the service's compose healthcheck, so a
    workload that depends on it starts against something serving.
    `wait_timeout` is a ceiling in seconds, 0 = none. Requires docker
    compose v2.17.0+.

    `shared` declares that this compose stack is MACHINE infrastructure
    every git worktree of the repo uses — one postgres, one NATS — rather
    than something each checkout runs for itself. forge then drives it from
    the repo's PRIMARY checkout, whichever worktree runs `forge env up`:
    `file` and `env_file` resolve there, and so does every relative bind
    mount in the file. Without it, a linked worktree's compose project has
    the same NAME (the directory basename) but different absolute mount
    sources, so compose sees a changed config and RECREATES the shared
    containers out from under every other stack, then leaves them mounting
    files inside that worktree. Pair it with `fp.write_file(...,
    shared=True)` for any config the shared stack mounts.

    `optional` declares the service a convenience the app does not need in
    order to run (local observability, a mail catcher). `forge env up`
    brings it up when the Docker daemon answers; when it does not, it skips
    the service with one warning naming what was skipped, why, and how to get
    it, then brings up everything else. A service that is not optional (the
    default) still fails the run, with an error that names Docker. Only
    `forge env up` consults it: `forge env deploy` of a compose service
    needs Docker whatever this says.
    """
    type: "compose" = "compose"
    # The compose service name. Default: the workload's name.
    service?: str
    file: str = "docker-compose.yml"
    env_file?: str
    wait: bool = True
    wait_timeout: int = 0
    env: {str: str} = {}
    shared: bool = False
    optional: bool = False

    check:
        wait_timeout >= 0, "OnCompose.wait_timeout must be >= 0 (0 = no explicit ceiling)"

schema OnCluster:
    """A Kubernetes cluster you operate. The workload renders as a
    `forge.dev/v1alpha1 Workload` record in `output.manifests`, and forge
    expands it through pkg/deploy.RenderWorkloads under the Full profile.
    `target` names the kubectl context, namespace and registry."""
    type: "cluster" = "cluster"
    target: ClusterTarget

schema OnHosted:
    """The forge control plane (Reliant cloud or another): the workload's
    spec is published as a Workload CR and the platform renders it under
    the Restricted profile. Requires `Bundle.control_plane`. The platform
    owns every placement fact except one: the CPU architecture its
    nodes run, which forge needs at BUILD time. `platform` declares it (the
    reliant platform's node pools are amd64), so a hosted image's arch is
    a property of the platform, never of the machine running `forge build`
    (an arm64 Mac would otherwise push an arm64 image the nodes cannot exec).
    Override only for a control plane whose pools are arm64.

    `protection` declares an access gate for the binding's platform URL
    (forge.Protection): who may load it before the app sees a request.
    Only a workload or a frontend has a URL to gate, so every other schema
    that binds OnHosted (a database, bucket, store, LLM, email, identity)
    refuses it. Unset, a binding in a preview instance (Bundle.preview)
    records one by default. Rely on a gate only with a control plane that
    advertises `enforces-protection`: another may serve the URL to anyone,
    or may still apply the gate. `modes = []` keeps a URL public; load
    `deploy/protection`.

    `keep_asset_releases` is the one field a FRONTEND binding reads and a
    workload binding refuses: how many releases' content-hashed assets
    (the frontend's `asset_dir`) the hosted site serves, the release going
    live included. A tab opened before a deploy keeps lazy-loading the
    chunks its release built; the platform serves a missing one from the
    newest earlier release that has it. The same field, and the same count,
    as OnFirebase.keep_asset_releases. Unset: 10. At least 2 (the release
    going live plus the one open tabs run), at most 16 (how far back the
    platform's origin looks). The env keeps at least that many archived
    releases. Declaring it needs a control plane that honours it
    ("honors-keep-asset-releases"); one that does not is refused at deploy,
    naming it, rather than silently serving its own default."""
    type: "hosted" = "hosted"
    platform: str = "amd64"
    protection?: Protection
    keep_asset_releases?: int

    check:
        platform in ["amd64", "arm64"], "OnHosted.platform must be 'amd64' or 'arm64' (the GOARCH of the control plane's platform's nodes)"
        keep_asset_releases == Undefined or keep_asset_releases == None or (keep_asset_releases >= 2 and keep_asset_releases <= 16), \
            "OnHosted.keep_asset_releases must be between 2 and 16 — at least the release going live plus the one open tabs are still running (fewer deletes the chunks those tabs lazy-load next), at most the 16 releases the platform's origin looks back through"

schema Protection:
    """Who may load a hosted URL before the app sees the request: the
    platform's access gate in front of a workload or frontend on
    `forge.OnHosted`, declared per env on its runtime binding.

        web | {runtime = forge.OnHosted {protection = forge.Protection {}}}   # team only
        web | {runtime = forge.OnHosted {protection = forge.Protection {modes = []}}}  # public
        web | {runtime = forge.OnHosted {protection = forge.Protection {
            modes = ["org_members", "password"]
            password = forge.ManagedSecret {name = "PREVIEW_PASSWORD"}
        }}}

    `modes` are alternatives; any one admits a visitor:

      * "org_members"  — signed in to the platform as a member of the org
                         that owns the env.
      * "bypass_token" — a token minted for this env, for CI, end-to-end
                         tests, webhooks and probes.
      * "password"     — a shared password, read from the env's secret
                         store (`password`, a forge.ManagedSecret), never
                         from KCL. A paid-plan feature on Reliant Cloud.

    An empty `modes` is an explicit "public". `exempt_paths` are path
    prefixes served without the gate (a webhook receiver, /.well-known);
    `session_hours` is how long a visitor stays admitted after passing it.

    The gate is the PLATFORM's, in front of the app: it never reads,
    consumes or replaces the app's own sign-in (the request's
    Authorization header reaches the app untouched).

    Unset on a binding, a preview instance (Bundle.preview, which `forge
    env preview create` binds) resolves to `forge.Protection {}` (org
    members and bypass tokens) and every other env to public. The resolved
    gate of each binding is recorded in the release shape (`protection`).
    Only a control plane that advertises `enforces-protection` promises it;
    another may serve the URL to anyone, or may still apply the gate. Load
    `deploy/protection`.
    """
    modes: ["org_members" | "bypass_token" | "password"] = ["org_members", "bypass_token"]
    password?: ManagedSecret
    exempt_paths: [str] = []
    session_hours: int = 168

    check:
        len(modes) == len({m = None for m in modes}), "Protection.modes ${modes} lists a mode twice"
        ("password" in modes) == bool(password), \
            "Protection.password is required exactly when modes includes \"password\": name the env's secret-store value, password = forge.ManagedSecret {name = \"PREVIEW_PASSWORD\"}"
        not password or not password.optional, "Protection.password cannot be optional: a gate with no password would admit nobody, or everybody"
        all p in exempt_paths { p.startswith("/") and p != "/" }, \
            "Protection.exempt_paths ${exempt_paths}: each entry is a path prefix starting with / and never / itself (a public binding is modes = [])"
        len(exempt_paths) == len({p = None for p in exempt_paths}), "Protection.exempt_paths ${exempt_paths} lists a path twice"
        1 <= session_hours <= 720, "Protection.session_hours ${session_hours} must be 1..720 (30 days)"

# Whether a runtime binding declares a forge.Protection: only a hosted
# workload or frontend may. Every other schema that binds OnHosted refuses it
# with this, in its own check block.
_declares_protection = lambda rt: any -> bool {
    bool(rt and rt.type == "hosted" and rt.protection)
}

# Match hostlaunch.ExeName for a declared target. Do not append a second
# extension when the output name already ends in .exe (in any casing).
_build_variant_filename = lambda v: BuildVariant -> str {
    v.output_name + (".exe" if v.goos == "windows" and not v.output_name.lower().endswith(".exe") else "")
}

schema BuildOnly:
    """Built and shipped, never run: a CLI in a release artifact, an image
    other workloads pull. `build_variants` emits several binaries from one
    Go build (different ldflags / tags / arch)."""
    type: "build-only" = "build-only"
    build_variants: [BuildVariant] = []

    check:
        len([v.output_name for v in build_variants if v.output_name]) == len({v.output_name: None for v in build_variants if v.output_name}), \
            "BuildOnly.build_variants: two variants share an output_name — each would overwrite the other's binary"
        len([v.output_name for v in build_variants if v.output_name]) == len({_build_variant_filename(v): None for v in build_variants if v.output_name}), \
            "BuildOnly.build_variants: two variants write the same binary filename after adding the Windows .exe suffix"

# The env-var names forge sets for an OnExternal hook. A hook's own `env`
# may not redefine one: forge's value would win anyway, so a redefinition
# could only ever be a silently ignored line.
EXTERNAL_HOOK_ENV: [str] = [
    "FORGE_ENV", "FORGE_WORKLOAD", "FORGE_PROJECT", "FORGE_PROJECT_DIR",
    "FORGE_IMAGE", "FORGE_DIGEST", "FORGE_VERSION", "FORGE_RELEASE",
    "FORGE_PREVIOUS_DIGEST", "FORGE_HOOK",
    "FORGE_ARTIFACT", "FORGE_ARTIFACT_VERSION", "FORGE_ARTIFACT_URI",
    "FORGE_ARTIFACT_INTEGRITY", "FORGE_ARTIFACT_FILE", "FORGE_PREVIOUS_VERSION",
    "FORGE_RELEASE_COMMIT",
]

_hook_problems = lambda name: str, argv: any -> [str] {
    _given = argv is not Undefined and argv is not None
    _empty = _given and len(argv) == 0
    _blank = _given and not _empty and not argv[0]
    (["OnExternal.${name} is an empty argv: drop the field (no hook), or name the program to run"] if _empty else []) \
        + (["OnExternal.${name}[0] is empty: the first element is the program forge execs"] if _blank else [])
}

schema OnExternal:
    """Your own deploy tooling runs the workload (Helm, Fly.io, Cloud Run,
    ECS, Argo CD, a script); forge records the release, builds and pushes
    the image when the workload declares a build, and hands the frozen
    digest to YOUR tool.

    Four optional hooks, each an ARGV list exec'd with no shell (so nothing
    is quoted or word-split for you). A `$FORGE_IMAGE`-style token inside an
    element is replaced by forge's value for that variable; only forge's own
    FORGE_* names are substituted, and the element stays ONE argument
    whatever the value holds. Write the unbraced `$FORGE_X`: KCL
    interpolates a dollar-brace in a string literal itself.

      * `status` — read-only. Prints ONE JSON object on stdout:
          {"digest": "sha256:…", "version": "…", "image": "…", "health": "…"}
        `digest` is what is RUNNING (the same field `forge env status`
        reads off a cluster); the others are optional. `health` is one of
        healthy | degraded | absent | unknown. `forge env verify` compares
        `digest` to the env's promoted pin; `forge env deploy` reads it
        first and passes it on as FORGE_PREVIOUS_DIGEST (and `version` as
        FORGE_PREVIOUS_VERSION). A workload with NO image whose release
        records one file for it (a build's declared output: an app build,
        a function bundle — see forge.BuildOutput) is identified by that
        file's version instead: verify and deploy compare `version` with
        FORGE_ARTIFACT_VERSION, and `digest` may be omitted.
      * `plan` — read-only dry run of a deploy. Exit 0 = no change, 2 =
        changes (the `helm diff --detailed-exitcode` / `terraform plan
        -detailed-exitcode` convention); any other exit is an error. Its
        output is YOUR diff: forge shows it and never parses it.
      * `deploy` — `forge env deploy` runs it for this workload; exit 0 =
        shipped.
      * `health` — run after `deploy` succeeds; exit 0 = healthy.

    Every hook is optional. With NO hooks the binding is RECORD-ONLY: forge
    builds (when there is a build), records the release and the promotion,
    and leaves running it to whatever already does — your CI, Argo, a
    person. A missing `status` or `plan` makes `forge env verify` report
    the workload UNVERIFIED, never "no diff".

    Hook environment, beside the inherited process environment: `env`
    below, then (when `pass_env`) the workload's own env, then forge's
    FORGE_* set, which wins:

      FORGE_ENV              the env name
      FORGE_WORKLOAD         the workload's name
      FORGE_PROJECT          the forge project name
      FORGE_PROJECT_DIR      the project root (hooks run there by default)
      FORGE_IMAGE            the image to run: repo@sha256:… when pinned
      FORGE_DIGEST           sha256:… alone; "" when not pinned
      FORGE_VERSION          the image's version tag (the deploy's tag)
      FORGE_RELEASE          the release the env is promoted to ("" unbound)
      FORGE_PREVIOUS_DIGEST  what `status` reported running before this
                             deploy; "" without a status hook
      FORGE_HOOK             status | plan | deploy | health
      FORGE_ARTIFACT         the release's file artifact for the workload
                             (`<workload>/<path>`); "" when the release
                             records none, or several
      FORGE_ARTIFACT_VERSION its version (BuildOutput.version_cmd's, else
                             its path)
      FORGE_ARTIFACT_URI     its URI (BuildOutput.uri_cmd's); "" when none
      FORGE_ARTIFACT_INTEGRITY  sha256:<hex> of its bytes
      FORGE_ARTIFACT_FILE    a file holding exactly those bytes: the one in
                             this checkout when it hashes to
                             FORGE_ARTIFACT_INTEGRITY, else the copy the cut
                             kept (BuildOutput.keep_copy), fetched and
                             verified; "" when neither exists
      FORGE_PREVIOUS_VERSION the `version` `status` reported before this
                             deploy

    `pass_env = True` also hands the hooks the workload's literal env values
    and every secret-backed entry the env's secret provider resolves by
    name (a secret it cannot resolve is named on stderr, never passed
    empty). Off by default: deploy tooling rarely needs the app's env, and
    secrets should not reach a process that did not ask for them.

    ROLLING BACK is deploying an earlier release (`forge env deploy <env>
    <older-release>`, labelled `direction: BEHIND` in the plan and bounded by
    the env's rollback floors, like every runtime): `deploy` runs again with
    that release's image (FORGE_IMAGE) or file artifact (FORGE_ARTIFACT_*).
    A workload whose platform can never take a shipped artifact back (an app
    store keeps every build it accepts) sets `irreversible` to say why: a
    deploy that would move it to an earlier release's artifact is then
    refused with that reason before anything is written, and the rest of the
    env can still roll back without it (`--target`).

    It is a runtime BINDING, like OnCluster: the workload stays declared
    once in workloads.k, and staging may bind it OnCluster while prod binds
    it OnExternal. forge renders no manifests for it.
    """
    type: "external" = "external"
    status?: [str]
    plan?: [str]
    deploy?: [str]
    health?: [str]
    # Extra environment for every hook. FORGE_* names are forge's.
    env: {str:str} = {}
    # Pass the workload's resolved env (literals + provider-resolved
    # secrets) to the hooks. See above.
    pass_env: bool = False
    # Where the hooks run. Relative to the project root; default the root.
    working_dir?: str
    # Per-hook ceiling in seconds. A hook still running is killed and the
    # step fails (status/plan: the workload reads as an error, not a match).
    timeout: int = 900
    # The CPU architecture the image runs on, which forge needs at BUILD time
    # when it builds the image (the same fact as OnHosted.platform): an arm64
    # laptop building for an amd64 Cloud Run must still produce amd64.
    platform: str = "amd64"
    # Why an artifact this workload shipped can never be taken back (an app
    # store refuses a build number it has seen). Set: a deploy that moves it
    # to an EARLIER release's artifact (direction BEHIND) is refused with
    # this reason. "" (the default): rolling back runs `deploy` again with
    # the earlier release's artifact.
    irreversible: str = ""
    # The platform builds this workload from git, not from an image or a
    # file forge built (a Git-backed Render service, a git-push PaaS). The
    # release then pins the commit it was cut from as the workload's
    # artifact (a clean tree is required: uncommitted changes are no
    # commit's), `deploy` ships $FORGE_RELEASE_COMMIT, and `status` reports
    # {"commit": ...}, which `forge env verify` compares with it.
    from_commit: bool = False

    check:
        len(_hook_problems("status", status) + _hook_problems("plan", plan) + _hook_problems("deploy", deploy) + _hook_problems("health", health)) == 0, \
            "; ".join(_hook_problems("status", status) + _hook_problems("plan", plan) + _hook_problems("deploy", deploy) + _hook_problems("health", health))
        all k in env { k not in EXTERNAL_HOOK_ENV }, \
            "OnExternal.env may not set ${[k for k in env if k in EXTERNAL_HOOK_ENV]}: forge sets FORGE_* itself and its value wins"
        timeout > 0, "OnExternal.timeout must be > 0 seconds — got ${timeout}"
        platform in ["amd64", "arm64"], "OnExternal.platform must be 'amd64' or 'arm64' (the GOARCH the image runs on) — got '${platform}'"

type Runtime = OnHost | OnCompose | OnCluster | OnHosted | BuildOnly | OnExternal

_invalid_annotation_keys = lambda a: any -> [str] {
    annotations_lib.invalid_keys(a) if a else []
}

# ---------------------------------------------------------------------------
# An app-flow health check.
# ---------------------------------------------------------------------------

schema FlowCheck:
    """An end-to-end invariant only the app can assert, exposed by the
    workload that holds the state as an HTTP endpoint: 2xx is healthy,
    anything else (typically 503) is not.

    `forge env smoke <env>` curls it. A route probe proves listeners are up;
    a flow check proves the APP works — smoke can be green while the
    managed-daemon flow is broken, because no built-in probe can express
    "every Ready daemon is attached to the gateway". The owning workload
    asserts that internally and answers 200/503, so smoke needs only a URL —
    no database credentials, no privileged command.

    DECLARED ON THE WORKLOAD that serves the endpoint, so it exists exactly
    where the workload does: an env that does not run the workload does not
    run its check, and there is no env filter to keep in step.

    WHERE THE URL COMES FROM — never written down, so there is no port to go
    stale. forge resolves it in the env being smoked, in this order:

      1. an HTTPRoute/GRPCRoute to the workload whose `path` covers this
         check's `path` (the route forwards it): the listener's origin
         plus `path`;
      2. a host workload's first listen port: http://localhost:<port><path>;
      3. a hosted workload's platform URL, from the control plane's status.

    A workload none of these reaches (a cluster workload with no route
    covering `path`) is reported by smoke as misdeclared, naming the fix —
    never silently skipped.
    """
    # The endpoint path on the workload, e.g. "/flow-health". Starts with "/".
    path: str
    # What the check asserts, in a sentence. Shown beside the verdict.
    description?: str
    # Label in the smoke table and --json. Default: "<workload>:<path>".
    name?: str

    check:
        path.startswith("/"), "FlowCheck.path must start with '/' (e.g. '/flow-health') — got '${path}'"

# ---------------------------------------------------------------------------
# A test lane that tests the workload's code.
# ---------------------------------------------------------------------------

schema TestLane:
    """A test lane whose runs cover this workload's code, by the name its
    runs are captured under (`forge test capture --lane <name>`):

        test_lanes = [forge.TestLane {name = "unit", required = True}, forge.TestLane {name = "e2e"}]

    It ties the lane's runs, flakes and coverage to the workload they test,
    which a lane name alone cannot. `required = True` says a release of the
    workload is expected to carry a passing run of the lane: recorded in the
    release shape for the control plane to flag a release without one. It
    refuses no promotion; gate one on a lane with `required_gates`.
    """
    name: str
    required: bool = False

    check:
        # pkg/testreport.ValidateLaneName's rule: a lane is one path segment.
        regex.match(name, r"^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$"), \
            "TestLane.name '${name}' is not a lane name: letters, digits, '-' and '_', starting with a letter or digit, at most 64 (e.g. unit or integration)"

# The lane names a workload's test_lanes declare more than once.
_dup_lane_names = lambda lanes: [TestLane] -> [str] {
    _names = [l.name for l in lanes]
    sorted({n: 0 for i, n in _names if n in _names[:i]})
}

# The values of FORGE_OBSERVE_RESOURCE_METRICS (forge/pkg/observe): which of
# the process and host resource metrics a Go workload reports. Workload's and
# ObservabilitySignals' `resource_metrics`.
RESOURCE_METRICS_MODES = ["auto", "all", "process", "host", "off"]

# Minutes in a Profiling.heap_interval ("15m", "2h"); 0 when malformed.
_profiling_minutes = lambda d: str -> int {
    (int(d[:-1]) * (60 if d.endswith("h") else 1)) if regex.match(d, r"^[0-9]+[mh]$") else 0
}

schema Profiling:
    """Which continuous profiles a Go workload captures, overriding the
    runtime's defaults (forge/pkg/observe, PROFILES.md) for this workload.

    Unset, a workload built on forge/pkg/observe captures a CPU profile of
    5s every 5 minutes, a live-heap snapshot and its goroutine stacks every
    two hours, and both also at once when the process passes 80% of its
    memory limit. Allocation counters, mutex and block profiles are off: allocation counters are cumulative since process
    start, so each snapshot repeats every allocation site the process ever
    had and grows with uptime (they were 97.7% of production's stored
    profile rows).

    Declare it to turn a type on for a while, or the heap cadence up:

        wl.worker | {profiling = forge.Profiling {alloc = True, heap_interval = "1m"}}

    or to take the goroutine stacks every cycle (continuously) instead of
    with the heap snapshot:

        wl.worker | {profiling = forge.Profiling {goroutine_interval = "5m"}}

    It renders FORGE_PROFILES (the selected types),
    FORGE_PROFILES_HEAP_INTERVAL and, when set, goroutine_interval as
    FORGE_PROFILES_GOROUTINE_INTERVAL and memory_pressure_percent as
    FORGE_PROFILES_MEMORY_PRESSURE, which the runtime reads at start; a
    value the workload's own `env` sets wins. It never turns profiling on:
    with profiles off for the env (OTEL_PROFILES_EXPORTER=none) nothing is
    captured whatever this says.
    """
    # A 5s CPU profile every cycle (every 5 minutes; FORGE_PROFILES_CPU_INTERVAL
    # and FORGE_PROFILES_CPU_DURATION in the workload's `env` change both).
    cpu: bool = True
    # The live heap (inuse_space, inuse_objects), every heap_interval.
    heap: bool = True
    # How often the heap snapshot (and `alloc`, when on) is taken: whole
    # minutes or hours, "1m" to "24h".
    heap_interval: str = "2h"
    # Cumulative allocation counters (alloc_space, alloc_objects), with the
    # heap snapshot. Exported cumulative, never as deltas.
    alloc: bool = False
    # Every goroutine's stack (grouped by stack, so a profile is one row per
    # distinct stack), every goroutine_interval and on memory pressure.
    goroutine: bool = True
    # How often the goroutine profile is taken: whole minutes or hours, "1m"
    # to "24h". Unset: every capture cycle, preserving the cadence of
    # explicit FORGE_PROFILES selections rendered by this block. Without a
    # profiling block or explicit FORGE_PROFILES, the runtime follows the heap.
    goroutine_interval?: str
    # Mutex contention, every cycle. Also sets the runtime's mutex sampling
    # rate while the process profiles.
    mutex: bool = False
    # Time blocked on channels and sync primitives, every cycle. Also sets the
    # runtime's block sampling rate while the process profiles.
    block: bool = False
    # The share of the memory limit (the container's, or GOMEMLIMIT,
    # whichever the process is nearer), in percent, at which the process
    # captures its heap and goroutine profiles at once, marked
    # forge.profile.trigger=memory_pressure. Unset: the runtime's default,
    # 80. 0 turns it off. Rendered as FORGE_PROFILES_MEMORY_PRESSURE.
    memory_pressure_percent?: int

    check:
        _profiling_minutes(heap_interval) >= 1 and _profiling_minutes(heap_interval) <= 1440, \
            "Profiling.heap_interval must be whole minutes or hours between 1m and 24h (e.g. \"15m\", \"1h\") — got '${heap_interval}'"
        goroutine_interval == Undefined or goroutine_interval == None or (_profiling_minutes(goroutine_interval) >= 1 and _profiling_minutes(goroutine_interval) <= 1440), \
            "Profiling.goroutine_interval must be whole minutes or hours between 1m and 24h (e.g. \"5m\", \"2h\") — got '${goroutine_interval}'"
        memory_pressure_percent == Undefined or memory_pressure_percent == None or (memory_pressure_percent >= 0 and memory_pressure_percent <= 100), \
            "Profiling.memory_pressure_percent must be 0 (off) or 1..100 — got ${memory_pressure_percent}"

schema WorkloadSkew:
    """Which frontend releases a service still serves: the backend half of
    version-skew handling (the frontend half is forge.FrontendSkew).

        skew = forge.WorkloadSkew {min_client_release = "20261216.211217-ee274516d5d8"}

    `min_client_release` is the OLDEST release a browser tab may have
    loaded and still be answered: a forge release id, the version `forge
    env deploy` cuts (`20261216.211217-ee274516d5d8`, or the `--release` a
    project names). It is the same id the service reports as FORGE_RELEASE
    and a tab sends as `x-forge-release` (the release its runtime config
    was rendered for), so both sides of the handshake speak one namespace.
    A tab on an older release is answered FailedPrecondition with
    `x-forge-error-reason: client_outdated`, and its runtime reloads onto
    the live release. Raise it deliberately, when a contract older tabs
    still call is retired. Unset: no floor. A client that sends no release
    (an older runtime, curl, another service) is never refused.

    Release ids are not orderable, so "older" is decided on SEQUENCES:
    the render passes the floor as FORGE_MIN_CLIENT_RELEASE and, when the
    `release_seqs` render option names it, its sequence as
    FORGE_MIN_CLIENT_RELEASE_SEQ (forge/pkg/serverkit). `forge env deploy`
    (and the bundle a `--release` build seals) binds `release_seqs` from
    the env's release ledger: a release's sequence is its cut time, the
    order rollback floors use. A floor the ledger does not hold, or a
    render with no release or no readable ledger, leaves the floor named
    to the service but NOT enforced; the deploy warns, and the service
    logs it once.

    PINNING (`pin_window`, `pin_max_replicas`) is declared here and NOT
    AVAILABLE YET: the render refuses either. It would keep the previous
    release's pods serving the sessions that loaded it for `pin_window`
    after a rollout (hosted only), at the cost of a second ReplicaSet and a
    longer window in which two releases share one database schema.
    """
    min_client_release?: str
    # Phase 3, refused by the render today: how long the previous release
    # keeps serving the sessions pinned to it ("30m", "2h").
    pin_window?: str
    # Phase 3, refused by the render today: the previous release's replica
    # cap during the window. Default 1.
    pin_max_replicas?: int

    check:
        not min_client_release or (regex.match(min_client_release, r"^[A-Za-z0-9_][A-Za-z0-9_.+-]*$") and len(min_client_release) <= 128), \
            "WorkloadSkew.min_client_release '${min_client_release}' must be a release id: the version `forge env deploy` cuts (letters, digits, `_`, `.`, `+`, `-`; at most 128 characters)"
        not pin_window or regex.match(pin_window, r"^[1-9][0-9]*[mh]$"), \
            "WorkloadSkew.pin_window must be whole minutes or hours, like \"30m\" or \"2h\" — got '${pin_window}'"
        pin_max_replicas == Undefined or pin_max_replicas == None or pin_max_replicas >= 1, \
            "WorkloadSkew.pin_max_replicas must be at least 1"

# ---------------------------------------------------------------------------
# The workload.
# ---------------------------------------------------------------------------

schema Workload:
    """Everything that runs: a service, worker, job, cron, operator or tool.

    The fields below `runtime` are v1alpha1.WorkloadSpec's, by the same
    names and types (see the module docstring). Every field has a default
    that is valid on its own, so a base declaration is COMPLETE and an env
    states only what it changes.
    """
    # --- Authoring-only (consumed by the lowering; not on the wire) ---
    name: str
    # HOW this workload's artifact is produced. Unset: forge builds
    # nothing for it (a third-party image, a compose service, a sibling
    # repo's binary). There is no synthesized default.
    build?: GoBuild | DockerBuild | ShellBuild | RemoteBuild
    # Conservative release cohorts. Key is a peer workload name, value is the
    # versioned compatibility contract required to carry that peer unchanged.
    # Absent = unknown (full cohort required); explicit {} = independent.
    # Deploy ORDER only across placements (the peer's placement goes first);
    # a peer in the same placement, or a build-only one, orders nothing.
    release_dependencies?: {str: str}
    # Extra declared immutable consumers (pre-pull, provisioning inputs, etc.).
    # Values are complete image references, pinned by workload/slot at render.
    release_inputs: {str: str} = {}
    # WHERE it runs. Required by the time the env renders it: the env binds
    # it (`wl.x | {runtime = ...}`), since the base declaration in
    # workloads.k is runtime-independent.
    runtime?: Runtime
    # The DELIVERY UNIT this workload's objects belong to. A bundle splits each
    # real cluster into trees by unit and phase; a reconciler applies a unit's
    # trees after the units it is `after` (Bundle.delivery_units). Unset: the
    # default unit, `base`. Authoring-only: it places objects, it is not on
    # the wire.
    delivery_unit?: str
    # The SENSITIVE config fields this workload reads, by ENV_VAR name.
    # Pass it to the generated `config_gen.<x>ConfigEnvMap(cfg,
    # config_secrets)`, which projects a secret for exactly these names:
    # a credential reaches only the workloads that declare it, so one
    # feature's missing Secret key cannot stall every pod in the namespace
    # (CreateContainerConfigError, no application log). Non-sensitive
    # config needs no entry: it projects to every workload as a value.
    # Nothing renders FROM this list: a name the final `env` does not carry
    # fails the render (an app in another language delivers it itself:
    # `env = {JWT_SECRET = forge.ManagedSecret {name = "JWT_SECRET"}}`).
    config_secrets: [str] = []
    # App-flow health checks `forge env smoke` runs against this workload.
    # See FlowCheck.
    flow_checks: [FlowCheck] = []
    # The test lanes that test this workload's code (`forge test capture
    # --lane <name>`), so a lane's runs read against the workload they
    # cover. Recorded in the release shape; nothing renders from it.
    # See TestLane.
    test_lanes: [TestLane] = []
    # The components this workload's process runs besides the one it is
    # named for, by component name. A subcommand that mounts several
    # components (control-plane's `admin-api` serves six admin services) is
    # ONE workload, and which components it mounts is decided in the
    # project's Go, where forge cannot see it; this states it. `forge lint`
    # then does not report those components as undeployed, and `forge
    # scaffold` does not declare a second workload for one. Nothing renders
    # from it: it never changes what deploys.
    serves?: [str]
    # The workloads this one is only useful beside (a local alert evaluator
    # needs the Alertmanager and ClickStack it reads). When `forge env up`
    # skips an optional OnCompose workload named here, this one is skipped
    # with it instead of starting against nothing. Authoring-only: it never
    # changes what is rendered or deployed, and the names must be declared.
    requires?: [str]
    # The composition-graph ROOT this forge-built workload's process runs: a
    # //forge:root struct in internal/app, or the default `server`. Bind it
    # with `| config_gen.root_of("<root>")`, which sets this and the `args`
    # that run it (an unknown root fails the render), and project the env
    # with `config_gen.workloadEnvMap(cfg, w)`: exactly the config the root
    # reaches, so a worker root is never handed the API's credentials.
    # Authoring-only: nothing renders from it but that env.
    root?: str
    # GOMEMLIMIT, derived from the container's memory limit. The Go runtime
    # does not read its cgroup limit: left alone, its heap grows toward
    # GOGC's target and the kernel OOM-kills the pod before the collector
    # feels any pressure. On a runtime with a container memory limit
    # (forge.OnCluster, forge.OnHosted) forge sets GOMEMLIMIT to this
    # percent of that limit (the declared limit, else the request, which
    # the renderer uses as the limit), rounded down to whole MiB.
    #
    #   unset: 90 for a workload forge builds with forge.GoBuild; nothing for
    #          any other, because forge cannot see that a ShellBuild, a
    #          sibling repo's image or a third-party image is a Go binary.
    #          Declare it for those.
    #   0:     opt out.
    #
    # Never applied when `env` sets GOMEMLIMIT or GOGC: a workload that
    # tunes its own GC owns all of it. At most 95, because the limit also
    # has to hold what the Go runtime does not count (cgo allocations, the
    # mapped binary).
    go_memory_limit_percent?: int
    # Continuous-profiling override for this workload (see Profiling).
    # Unset: the runtime's defaults, a 5s CPU profile every 5 minutes, the
    # live heap and the goroutine stacks every two hours, and both also at
    # once past 80% of the memory limit. Rendered as FORGE_PROFILES /
    # FORGE_PROFILES_HEAP_INTERVAL / FORGE_PROFILES_GOROUTINE_INTERVAL /
    # FORGE_PROFILES_MEMORY_PRESSURE on every runtime that runs a process;
    # the workload's own `env` wins.
    profiling?: Profiling
    # Which process and host resource metrics this workload reports (CPU, RSS,
    # fds, threads; the machine's CPU, load, memory and volumes, or in a pod
    # its cgroup), overriding the env's ObservabilitySignals.resource_metrics:
    #
    #   "auto":    the runtime's default: both, and inside a Kubernetes pod the
    #              container's cgroup instead of the node
    #   "all":     both, with the whole machine even inside a pod
    #   "process": the process only
    #   "host":    the machine (or cgroup) only
    #   "off":     neither; the sampler does not start
    #
    # Unset: the env's setting, else the runtime's "auto". Rendered as
    # FORGE_OBSERVE_RESOURCE_METRICS on every runtime that runs a process; the
    # workload's own `env` wins.
    resource_metrics?: str
    # How what this workload runs is observed when forge did not build it (a
    # third-party image): scrapes, log parsing, OTLP env remaps, profiles,
    # checks and alerts (see forge.Telemetry). The target IS this workload:
    # its service name, pods and ports come from it. Authoring-only: it
    # renders into output.telemetry, never into the spec.
    telemetry?: Telemetry
    # Service level objectives for the rpcs this workload serves (see
    # forge.Slo): each generates burn-rate alerts, and a control plane
    # computes its error budget. An env patches one by name with
    # forge.patch_slos (a target, or enabled = False). Authoring-only: it
    # renders into output.slos, never into the spec.
    slos: [Slo] = []
    # Which platform events about this workload (its alerts, issues,
    # crash loops ...) may reach Reliant automations; it only narrows (see
    # forge.AgentEvents). Authoring-only: it renders into the env's
    # output.agent_events, never into the spec. UNSET = every event about it
    # is eligible.
    agent_events?: AgentEvents
    # Which frontend releases this service still answers (see
    # WorkloadSkew). Service kind only. Authoring-only: it renders as the
    # workload's `skew`, never into the spec.
    skew?: WorkloadSkew

    # --- v1alpha1.WorkloadSpec ---
    kind: str = "service"
    # A third-party image, or the artifact name of a forge-built one.
    # Unset on a built workload: the build's output_name, else the name.
    image?: str
    command?: [str]
    # The entrypoint's arguments — for a forge-built binary, the
    # subcommand. The same args select it on every runtime.
    args?: [str]
    replicas: int = 1
    # A replica RANGE instead of `replicas`: a HorizontalPodAutoscaler moves
    # the Deployment between minReplicas and maxReplicas (at most 10) to hold
    # the pods' average CPU at cpuTargetPercent of their request (default 70).
    #
    #   autoscale = forge.Autoscale {minReplicas = 2, maxReplicas = 6}
    #
    # Service and worker kinds only. The autoscaler owns the count, so leave
    # `replicas` unset; refused beside storageGiB and strategy = "Recreate".
    # forge.OnCluster renders it; forge.OnHosted needs a control plane that
    # applies it; host, compose and build-only refuse it.
    autoscale?: tiers.Autoscale
    resources?: tiers.Resources
    # name -> a literal, or a reference: forge.SecretRef | ConfigMapRef |
    # FieldRef | ManagedSecret | DatabaseRef | WorkloadURL. Insertion order
    # is kept (Kubernetes `$(VAR)` expansion reads only EARLIER entries).
    env: {str: EnvValue} = {}
    ports?: [tiers.Port]
    probes?: tiers.Probes
    storageGiB?: int
    schedule?: str
    before?: [str]
    deployPhase?: str
    namespacedRBAC?: [tiers.PolicyRule]
    clusterRBAC?: [tiers.PolicyRule]
    # The config-read defaults of the workload's namespaced Role: unset, get,
    # list and watch on every ConfigMap and Secret in its namespace. The
    # least-privilege form names what it reads, or nothing:
    #
    #   configRead = forge.ConfigRead {scope = "Named", secrets = ["app-tls"]}
    #   configRead = forge.ConfigRead {scope = "Named"}     # reads none
    #
    # Declared RBAC and an operator's leader-election lease are unaffected.
    configRead?: tiers.ConfigRead
    # The custom resource kinds an operator's manager owns; forge derives its
    # ClusterRole rules on them (with `group`). May be empty — see the check.
    crds?: [str]
    group?: str
    version?: str
    leaderElection?: bool
    serviceAccount?: str
    serviceAccountAnnotations?: {str:str}
    sidecars?: [tiers.Container]
    volumes?: [tiers.Volume]
    nodeSelector?: {str:str}
    tolerations?: [tiers.Toleration]
    podAnnotations?: {str:str}
    # How the Deployment replaces its pods: "RollingUpdate" (the Kubernetes
    # default — surges a new pod before the old one stops, so two versions
    # run at once) or "Recreate" (stops every old pod first, so exactly one
    # version ever runs, at the cost of a gap with none). Declare Recreate
    # when the replica count is a CORRECTNESS bound rather than a capacity
    # choice. Refused beside storageGiB when RollingUpdate: a ReadWriteOnce
    # volume deadlocks the surge pod.
    strategy?: str
    # Ranks these pods against everything else competing for a node, so a
    # pod is not preempted by neighbours that carry a class. The
    # PriorityClass is cluster-scoped and must ALREADY EXIST on every
    # cluster this lands on — a pod naming a missing one is refused at
    # admission. Unset = the cluster default. Full profile only.
    priorityClassName?: str
    # Opt the pods IN to Kubernetes' service links (an env var per Service in
    # the namespace: <NAME>_PORT=tcp://ip:port, <NAME>_SERVICE_HOST, ...).
    # Unset renders enableServiceLinks: false — those names collide with
    # typed config (a Service `temporal` injects TEMPORAL_PORT, which an int
    # port field then fails to parse). Resolve Services by DNS or explicit
    # env. Full profile only.
    enableServiceLinks?: bool
    # Pod-identity overrides (uid/gid, fsGroup, read-only root filesystem).
    securityContext?: tiers.PodSecurity
    # Overrides the grace period Go derives from the drain env
    # (PRE_STOP_DELAY + SHUTDOWN_TIMEOUT). Full profile only.
    terminationGracePeriodSeconds?: int
    # Seconds a stopping pod keeps running before SIGTERM, so load balancers
    # drop it from its Service first: for a server forge did not build (a
    # DockerBuild, a third-party image), which reads no PRE_STOP_DELAY and
    # closes its listener while still routed. A forge-built server needs
    # none. Rendered as the main container's preStop `sleep` (Kubernetes
    # 1.30+; no shell needed in the image), and the derived grace period
    # grows by it. 0-120; long-running kinds only. On the host runtime
    # `forge env down` waits this much longer before SIGKILL.
    preStopSeconds?: int
    # A job or cron run's deadline. On the host runtime it is the process
    # timeout.
    activeDeadlineSeconds?: int
    # How many times a failed job is tried again (0-10): 2 means up to three
    # attempts, 0 exactly one. Each attempt has a pod of its own, so none is
    # stopped halfway and a failed one keeps its log.
    # Unset, the container restarts in the same pod and the Job fails at the
    # sixth restart, stopping the attempt that restart has just begun.
    # All attempts, and the waits between them, share activeDeadlineSeconds and
    # the time the deploy waits for the job (--rollout-timeout, 5 minutes when
    # not set): a high limit needs both. On the host runtime a job runs once.
    # A standalone job only.
    backoffLimit?: int
    # How many finished Jobs a cron keeps (Kubernetes' defaults: 3 and 1),
    # and how long each finished Job is kept. Cron only.
    successfulJobsHistoryLimit?: int
    failedJobsHistoryLimit?: int
    ttlSecondsAfterFinished?: int
    # How a cron's ticks fire: concurrencyPolicy ("Allow" | "Forbid" |
    # "Replace", what happens when a run is still going at the next tick),
    # startingDeadlineSeconds (10-86400, how late a tick may still start) and
    # timeZone (an IANA name such as "Europe/Berlin" the schedule is read in).
    # Each renders only when set; unset keeps Kubernetes' defaults (Allow, no
    # deadline, the controller's zone). Cron only.
    concurrencyPolicy?: str
    startingDeadlineSeconds?: int
    timeZone?: str

    check:
        not delivery_unit or regex.match(delivery_unit, r"^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$"), \
            "Workload.delivery_unit '${delivery_unit}' must be letters, digits, '.', '_' and '-' (it is a path segment in the bundle)"
        regex.match(name, r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$") and len(name) <= 63, \
            "Workload.name '${name}' must be an RFC-1123 label of at most 63 characters (it becomes every object's name)"
        kind in caps.WORKLOAD_KINDS, \
            "Workload.kind must be one of ${caps.WORKLOAD_KINDS} — got '${kind}'. A kind says HOW this runs, not what code is inside it."
        replicas > 0, "Workload '${name}': replicas must be positive"
        not telemetry or _tel_targets_self(telemetry), \
            "Workload '${name}': telemetry targets this workload itself, so selector, namespaces, cluster and address are refused (they come from its runtime)"
        isunique([s.name for s in slos]), \
            "Workload '${name}': an SLO name is unique within the workload; ${[s.name for s in slos]} repeats one"
        not slos or kind == "service", \
            "Workload '${name}': slos count the rpcs a service serves (rpc.server.* metrics), and a '${kind}' serves none. Declare them on the service workload"
        not telemetry or kind != "tool", \
            "Workload '${name}': telemetry is not supported for kind='tool' — a tool is never scheduled, so there is nothing to observe"
        go_memory_limit_percent == Undefined or go_memory_limit_percent == None or (go_memory_limit_percent >= 0 and go_memory_limit_percent <= 95), \
            "Workload '${name}': go_memory_limit_percent must be 0 (off) or 1..95 — got ${go_memory_limit_percent}. GOMEMLIMIT is a fraction of the container limit, and the limit also has to hold memory the Go runtime does not count."
        not resource_metrics or resource_metrics in RESOURCE_METRICS_MODES, \
            "Workload '${name}': resource_metrics must be one of ${RESOURCE_METRICS_MODES} — got '${resource_metrics}'"

        # --- cron ---
        not schedule or kind == "cron", \
            "Workload.schedule is only meaningful for kind='cron' — a '${kind}' has no schedule"
        kind != "cron" or schedule, "Workload '${name}': kind='cron' requires a schedule"
        not schedule or schedule in ["@hourly", "@daily", "@weekly", "@monthly", "@yearly"] or len(schedule.split(" ")) == 5, \
            "Workload.schedule must be a named expression (@hourly, @daily, ...) or a 5-field cron expression — got '${schedule}'"

        # --- test lanes ---
        len(_dup_lane_names(test_lanes)) == 0, \
            "Workload '${name}': test_lanes names ${_dup_lane_names(test_lanes)} twice"

        # --- root ---
        not root or build, \
            "Workload '${name}': root '${root}' names a root of a forge-built binary — a workload with no build runs no root"
        not root or not command, \
            "Workload '${name}': root '${root}' is run by the binary's own entrypoint and the root's args; drop `command`"

        # --- job ---
        kind != "job" or command or args, \
            "Workload '${name}': kind='job' requires a command or args — a one-shot with nothing to run is not a job"
        not before or kind == "job", \
            "Workload.before orders a one-shot job; it is only valid for kind='job'"
        not before or name not in before, "Workload.before must not name the workload itself"
        not before or BEFORE_ALL not in before or len(before) == 1, \
            "Workload.before = ['${BEFORE_ALL}'] already gates every workload — remove the other names (got ${before}), or drop the wildcard and enumerate."
        not deployPhase or deployPhase in ["pre-rollout", "post-rollout"], \
            "Workload.deployPhase must be 'pre-rollout' or 'post-rollout' — got '${deployPhase}'"
        not deployPhase or (kind == "job" and not before), \
            "Workload.deployPhase places a standalone one-shot Job (kind='job', no `before`) in the deploy; '${name}' is a '${kind}'${' with `before`' if before else ''} — remove deployPhase"

        # --- operator ---
        # No minimum on `crds`. An operator with none is real: one that owns
        # no CRD yet (`forge scaffold operator` declares it before `forge
        # scaffold crd` adds the first), or one that reconciles built-in
        # kinds only and states what it needs in `clusterRBAC`. `crds` is what
        # its derived ClusterRole covers, and an empty list derives nothing.

        # --- kind x capability (lib/capabilities.k) ---
        # A declaration the kind cannot express is REJECTED, naming the
        # field, the kind and the alternative, rather than rendered and
        # silently dropped.
        not namespacedRBAC or caps.supports(kind, caps.CAP_NAMESPACED_RBAC), \
            "Workload.namespacedRBAC is not supported for kind='${kind}' — a tool is never scheduled, so it has no pod to grant permission to (use kind='service' or kind='worker')."
        # A GATING job runs as an initContainer under the DEPENDENT's
        # ServiceAccount, so a Role for it would bind nothing.
        not namespacedRBAC or not before, \
            "Workload.namespacedRBAC is not supported on a gating job (before = ${before}): it runs as an initContainer in each dependent's pod, under the DEPENDENT's ServiceAccount, so a Role for '${name}' would bind nothing. Grant the rules on the dependents, or drop `before` to run '${name}' as a standalone Job with its own identity."
        not clusterRBAC or caps.supports(kind, caps.CAP_CLUSTER_RBAC), \
            "Workload.clusterRBAC is not supported for kind='${kind}' — a tool is never scheduled, so it has no pod to grant permission to."
        not configRead or caps.supports(kind, caps.CAP_NAMESPACED_RBAC), \
            "Workload.configRead is not supported for kind='${kind}' — a tool is never scheduled, so it has no Role to scope."
        not configRead or not before, \
            "Workload.configRead is not supported on a gating job (before = ${before}): it runs as an initContainer under the DEPENDENT's ServiceAccount, so '${name}' has no Role to scope."
        not configRead or configRead.scope in ["Namespace", "Named"], \
            "Workload '${name}': configRead.scope must be \"Namespace\" or \"Named\""
        not configRead or configRead.scope == "Named" or not (configRead.secrets or configRead.configMaps), \
            "Workload '${name}': configRead.secrets and configRead.configMaps need scope = \"Named\" — scope \"Namespace\" already reads every ConfigMap and Secret, so the names would narrow nothing."
        not activeDeadlineSeconds or kind in ["job", "cron"], \
            "Workload.activeDeadlineSeconds bounds a run to completion — only kind='job' or 'cron' completes; '${name}' is a '${kind}'"
        backoffLimit == Undefined or (kind == "job" and not before), \
            "Workload.backoffLimit says how often a failed one-shot is tried again — only a kind='job' without `before` has attempts of its own; '${name}' is a '${kind}'"
        (successfulJobsHistoryLimit == Undefined and failedJobsHistoryLimit == Undefined and ttlSecondsAfterFinished == Undefined) or kind == "cron", \
            "Workload.successfulJobsHistoryLimit, failedJobsHistoryLimit and ttlSecondsAfterFinished keep or expire a cron's finished Jobs — only kind='cron' has a Job history; '${name}' is a '${kind}'"
        (concurrencyPolicy == Undefined and startingDeadlineSeconds == Undefined and timeZone == Undefined) or kind == "cron", \
            "Workload.concurrencyPolicy, startingDeadlineSeconds and timeZone say how a cron's schedule fires — only kind='cron' has a schedule; '${name}' is a '${kind}'"
        not ports or caps.supports(kind, caps.CAP_PORTS), \
            "Workload.ports is not supported for kind='${kind}' — a tool is never scheduled and a batch kind (cron/job) runs to completion, so there is no pod anything can dial. Use kind='service'."
        replicas == 1 or caps.supports(kind, caps.CAP_REPLICAS), \
            "Workload.replicas is not supported for kind='${kind}' — a tool is never scheduled, and a batch pod's concurrency belongs to the batch object, so Kubernetes has nowhere to put this value."
        not probes or caps.supports(kind, caps.CAP_PROBES), \
            "Workload.probes is not supported for kind='${kind}' — a batch pod runs to completion, so a liveness probe would restart work that is merely still running, and a tool is never scheduled."
        not serviceAccountAnnotations or caps.supports(kind, caps.CAP_WORKLOAD), \
            "Workload.serviceAccountAnnotations is not supported for kind='${kind}' — a tool is never scheduled, so forge renders no ServiceAccount to annotate."
        len(_invalid_annotation_keys(serviceAccountAnnotations)) == 0, \
            "Workload '${name}': serviceAccountAnnotations has invalid annotation key(s) ${_invalid_annotation_keys(serviceAccountAnnotations)}: a key is `[prefix/]name`, where name is <= 63 chars of [A-Za-z0-9-_.] starting and ending alphanumeric, and prefix is a DNS subdomain (e.g. iam.gke.io/gcp-service-account)"
        not (serviceAccount and (serviceAccountAnnotations or namespacedRBAC or clusterRBAC or configRead)), \
            "Workload '${name}': serviceAccount = '${serviceAccount}' runs the pod as an EXISTING identity, so forge generates none — serviceAccountAnnotations and RBAC would land nowhere. Put them on '${serviceAccount}' where it is provisioned."
        not crds or caps.supports(kind, caps.CAP_CRDS), \
            "Workload.crds is only supported for kind='operator' — got '${kind}'. `crds` names the custom resources a controller-runtime manager owns."
        not storageGiB or storageGiB == 0 or replicas == 1, \
            "Workload '${name}': storageGiB needs replicas = 1 — one disk is attached to one pod (a Recreate rollout)"

        # --- autoscale (v1alpha1.WorkloadSpec.Validate states the same) ---
        not autoscale or kind in ["service", "worker"], \
            "Workload '${name}': autoscale is not supported for kind='${kind}' — only a service or a worker scales on load: an operator elects one leader, so more pods buy it nothing, and a batch kind (job/cron) or a tool has no Deployment to scale. Use replicas."
        not autoscale or autoscale.minReplicas <= autoscale.maxReplicas, \
            "Workload '${name}': autoscale.minReplicas (${autoscale.minReplicas if autoscale else 0}) must not exceed autoscale.maxReplicas (${autoscale.maxReplicas if autoscale else 0})"
        not autoscale or replicas == 1, \
            "Workload '${name}': replicas = ${replicas} is set beside autoscale — autoscale owns the replica count; set autoscale.minReplicas"
        not autoscale or not storageGiB, \
            "Workload '${name}': autoscale is not allowed with storageGiB — the volume is ReadWriteOnce, so a second replica can never mount it. Drop autoscale, or keep the data somewhere every replica can reach (a managed database or bucket)."
        not autoscale or strategy != "Recreate", \
            "Workload '${name}': autoscale is not allowed with strategy = \"Recreate\" — Recreate declares the replica count a correctness bound (one version, one pod set), which a count the autoscaler moves contradicts. Drop one."

# forge.Autoscale: the generated tiers.Autoscale, re-exported so an author
# writes `autoscale = forge.Autoscale {minReplicas = 2, maxReplicas = 6}`
# without a second import (fw.Autoscale is the same schema).
Autoscale = tiers.Autoscale

# forge.ConfigRead: the generated tiers.ConfigRead, re-exported for
# `configRead = forge.ConfigRead {scope = "Named", secrets = [...]}`.
ConfigRead = tiers.ConfigRead
