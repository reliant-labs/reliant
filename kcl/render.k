"""
Forge KCL — the lowering: `output = forge.render(bundle)`.

`render` is the ONE entrypoint (ADR 0002). A project's env main.k ends with
`output = forge.render(bundle)`; there is no other public top-level var, and
in particular no top-level `manifests` a bare `kcl run -S manifests |
kubectl apply` could consume: the cluster-bound workloads in the applyable
stream are forge.dev Workload RECORDS that forge expands in Go, so an apply
that bypasses forge could never be correct.

THE OUTPUT (internal/cli/testdata/render_contract/ pins it per runtime):

    project, env, image_tag
    lifecycle                 WHO APPLIES this env: "local" | "ephemeral",
                              or null for a real env reconciled from a
                              bundle. Never a refusal here — see Bundle
    applier                   "forge" for a real env forge applies by
                              declaration, until its units move (transitional),
                              else null
    secret_checks             "declared" when the deploy checks Secrets by
                              owner and reads none, present only then
    helm_chart_order          "per_cluster" when charts for different clusters
                              are applied at the same time, present only then
    hub_converges             the delivery units the hub converges, present only
                              when declared (a list, possibly empty)
    clusters, cluster_target, kubeconfig_secrets, connected_clusters
    network_policy            the env NetworkPolicy bundle's inputs, or null
    statefulset_resize        {image, release_owner, disabled} tuning of the StatefulSet
                              volume-resize Job, present only when declared
    secret_roller             {image, schedule, release_owner, disabled} tuning of the CronJob
                              that rolls a followed secret's consumers, present
                              only when declared
    workloads[]               EVERY workload, of every runtime:
        {name, kind, image, build, runtime, spec}
          image   — the REPOSITORY forge builds it into, registry host
                    included ("" when it builds none): the build-state /
                    release-ledger key, and where a push goes
          build   — the typed build, or null (forge builds nothing)
          runtime — {type: host|compose|cluster|hosted|build-only|external, ...}
          spec    — v1alpha1.WorkloadSpec JSON (the generated
                    tiers.workload_json), identical to the record's spec
    infra[], frontends[], databases[]
    apis[]                    the APIs the project serves (forge.API):
                              {name, kind: proto|openapi, spec, base_path,
                              database}, present only when declared
    schema_only_databases[]   databases declared for their schema only
                              (forge.Database), present only when declared.
                              A database of any kind that declares
                              `migrations` also carries {dialect, migrations
                              {dir, driver, apply, status, check}, orm
                              {package}, migration_safety}
    config_maps, gateways, http_routes, grpc_routes, runtime_classes,
    helm_charts, required_secrets, required_dns, secret_provider,
    rendered_secrets, control_plane
    bundled_charts[]          HelmCharts delivered in the bundle: delivery =
                              "bundle", and each MLStack Install (with the
                              `labels` stamped on its objects), present only
                              when there is one
    ml_stacks[]               the declared ML stacks (kcl/ml.k MLStack),
                              present only when declared
    ml_remediation[]          the declared remediation policies
                              (kcl/ml.k Remediation), one per stack that
                              declares one, present only when declared
    ml_spares[]               the declared hot spares (kcl/ml.k Spares),
                              one per forge.Spares, present only when declared
    evals[]                   the declared eval suites (kcl/eval.k EvalSuite),
                              present only when declared
    manifests[]               the applyable stream: RuntimeClasses,
                              Namespaces, ConfigMaps, one `forge.dev/v1alpha1
                              Workload` record per CLUSTER-bound workload
                              (a tool is never scheduled, so has none),
                              ManagedDatabase records, Gateway API objects,
                              then Bundle.manifests (forge.Manifests)

Missing optional fields in the runtime/build/infra/frontend blocks project as
`null`, not omitted, so the consumer sees stable keys.

WHAT THE LOWERING DECIDES (per workload, `_lower`):

  * the RUNTIME: the workload's own. There is no env-level default: an env
    is a list of per-workload bindings (ADR 0002 §2);
  * the IMAGE: a cluster workload's image is resolved here, against the env's
    tag and `-D image_digests`, so the record names exactly what the cluster
    pulls. The REGISTRY comes from the image itself — the author declares the
    full reference and forge appends only the tag/digest; an image naming no
    registry host is refused here, naming the workload. A hosted workload carries the
    artifact name (forge's hosted publish pins it to repo@digest) or the
    author's third-party image; host / compose / build-only run no image;
  * ENV: the map becomes the wire's list, with each reference in its
    channel; a forge.WorkloadURL is RESOLVED to a value for a host or
    cluster referrer and KEPT as a reference for a hosted one. Keys the
    author left unset are DERIVED (`_derived_env`): OTEL_SERVICE_NAME (the
    workload's name), OTEL_RESOURCE_ATTRIBUTES (env, project, release) and,
    for a Go process in a container with a memory limit, GOMEMLIMIT;
  * PROBES: `_default_probes`, ADR 0002 §5;
  * the RUNTIME MASK: `_mask_violations` refuses, naming the workload, the
    field and the reason, what the bound runtime cannot honour.

The Kubernetes objects a cluster workload becomes (Deployment, Service,
Jobs, RBAC, PDB, NetworkPolicy, ...) are NOT rendered here: that is
pkg/deploy.RenderWorkloads, the one renderer, which the CLI and the control
plane both run.

This file is a SIBLING of schema.k and workload.k so it references Bundle,
Workload etc. as bare names; `import .schema` would fork type identity.
"""

import crypto
import json
import regex
import .tiers
import .dashspec
import .lib.gateway as gw_lib
import .lib.jwks as jwks_lib
import .lib.labels as labels_lib
import .lib.workload_url as wurl_lib
import .lib.images as img_lib
import .lib.capabilities as caps
import .lib.crd as crd_lib
import .lib.build as build_lib
import .lib.flux as flux_lib
import .lib.eso as eso_lib
import .lib.openbao as openbao_lib
import .lib.external_secret as es_lib
import .lib.flux_delivery as flux_delivery_lib
import .lib.projected_kubeconfig as pkc_lib

# Bare aliases for schema instantiation inside lambda bodies (KCL v0.11).
_TWorkload = tiers.Workload
_TEnvVar = tiers.EnvVar
_TProbes = tiers.Probes
_TSecretKeyRef = tiers.SecretKeyRef
_TConfigMapKeyRef = tiers.ConfigMapKeyRef
_TFieldRef = tiers.FieldRef
_TManagedSecretRef = tiers.ManagedSecretRef
_TDatabaseRef = tiers.DatabaseRef
_TBucketRef = tiers.BucketRef
_TKeyValueStoreRef = tiers.KeyValueStoreRef
_TWorkloadURLRef = tiers.WorkloadURLRef
_TEmailRef = tiers.EmailRef
_TResources = tiers.Resources
_TManagedIdSecret = ManagedSecret
_TIdSecretRef = SecretRef

# ---------------------------------------------------------------------------
# Runtime resolution.
# ---------------------------------------------------------------------------

# A workload's runtime: its own. Undefined when unbound (Bundle's check
# names the workload).
_bound_runtime = lambda w: any -> any {
    w.runtime if w.runtime else Undefined
}

# A database runs on a cluster or on the control plane: its own runtime,
# else (Undefined) the env's primary cluster target.
_db_runtime = lambda db: any -> any {
    db.runtime if db.runtime else Undefined
}

# The names that occur more than once, sorted.
_duplicates = lambda names: [str] -> [str] {
    sorted([n for n in {x: 0 for x in names} if len([y for y in names if y == n]) > 1])
}

# Every name the env declares: the WorkloadURL namespace and `--target` set.
_env_names = lambda workloads: [any], infra: [any], frontends: [any] -> [str] {
    [w.name for w in workloads] + [i.name for i in infra] + [f.name for f in frontends]
}

# Everything that is published to the control plane.
_hosted_names = lambda workloads: [any], databases: [any], frontends: [any] -> [str] {
    [w.name for w in workloads if w.runtime and w.runtime.type == "hosted"] \
        + [db.name for db in databases if db.runtime and db.runtime.type == "hosted"] \
        + [f.name for f in frontends if f.runtime and f.runtime.type == "hosted"]
}

# A cloud-bound workload whose build produces an image, on a target that
# states no platform (see the Bundle check).
#
# The local-vs-cloud signal is the IMAGE's registry host, because that is
# where a registry is declared. A `localhost:`/`*.localhost` host can only be
# served to the dev host's own k3d cluster, so its nodes share the dev arch and
# an omitted platform correctly tracks it; any real remote host means nodes of
# a fixed, possibly different arch.
# A hostless image is NOT treated as cloud here: it is already a hard render
# error naming the workload (_check_image_names_registry), and that is the more
# precise complaint. Reporting a missing platform as well would ask the author
# to fix the wrong field.
_cloud_build_without_platform = lambda w: any -> bool {
    _rt = w.runtime
    _host = img_lib.registry_host(w.image if w.image else "")
    bool(_rt and _rt.type == "cluster" and not _rt.target.platform \
        and _host and not is_local_registry(_host) and builds_an_image(w))
}

# ---------------------------------------------------------------------------
# WHO APPLIES: the Bundle.lifecycle declaration's support.
#
# A declared lifecycle ("local" / "ephemeral") claims forge may apply to this
# env DIRECTLY. That claim is only honest for a cluster forge itself creates
# and can throw away, so the Bundle check below tests it against every
# kubectl context the env's objects actually land on.
# ---------------------------------------------------------------------------

# Every kubectl context this env's objects target, deduplicated and sorted.
#
# EVERY placement, not just the workloads': a declaration is only as strong
# as its weakest target, and an env that runs one `forge.Manifests` group or
# one Gateway on a cloud cluster is applying to that cloud cluster. Reading
# only `cluster_target` would let such an env claim local while deploying to
# GKE, which is exactly the hole this check exists to close.
# Every field is passed explicitly rather than taking the Bundle, because a
# schema `check:` block has no `self` — it reads its own fields by bare name,
# so a helper it calls must be given them.
_targeted_contexts = lambda workloads: [any], databases: [any], cluster_target: any, \
                            gateways: [any], http_routes: [any], grpc_routes: [any], \
                            helm_charts: [any], manifests: [any], generated: [any], rendered_secrets: [any], \
                            ml_stacks: [any], observability: any -> [str] {
    _from_workloads = [w.runtime.target.cluster for w in workloads \
        if w.runtime and w.runtime.type == "cluster" and w.runtime.target]
    _from_databases = [db.runtime.target.cluster for db in databases \
        if db.runtime and db.runtime.type == "cluster" and db.runtime.target]
    _from_primary = [cluster_target.cluster] if cluster_target else []
    # A Cluster REFERENCE denormalizes to its derived `.context`; a raw
    # forge.Manifests states the context as a string.
    _from_gateways = [g.cluster.context for g in gateways if g.cluster]
    _from_http = [r.cluster.context for r in http_routes if r.cluster]
    _from_grpc = [r.cluster.context for r in grpc_routes if r.cluster]
    _from_charts = [_eso_context(h) for h in helm_charts if h.cluster]
    _from_manifests = [m.cluster for m in manifests if m.cluster]
    _from_generated = [g.cluster for g in generated if g.cluster]
    _from_secrets = [s.cluster for s in rendered_secrets if s.cluster]
    # Installs apply charts; clusters with no forge workload also receive an
    # agent (a deprecated ML component scrape, or a forge.NodeAgent in
    # Observability.node_agents) when observability has a destination. Use the same placement
    # helper as agent rendering so lifecycle and Flux validate actual targets.
    _from_agents = [t.cluster for t in _cluster_targets(_obs_workloads([], ml_stacks, observability))] \
        if observability and observability.enabled and observability.destination else []
    _from_ml = _ml_install_contexts(ml_stacks) + _from_agents
    _all = _from_workloads + _from_databases + _from_primary + _from_gateways \
        + _from_http + _from_grpc + _from_charts + _from_manifests + _from_generated + _from_secrets + _from_ml
    sorted([c for c in {x: 0 for x in _all if x}])
}

# A context forge CREATES and can delete: a k3d cluster.
#
# Two ways to qualify, because forge has two ways to own a local cluster and
# both are legitimate:
#
#   1. it is declared in `Bundle.clusters` with `provider = "k3d"` — the
#      declarative path, where `forge env up` reconciles the cluster at the
#      head of the run;
#   2. its context follows k3d's own `k3d-<name>` convention — the
#      `deploy/k3d.yaml` path the scaffolded dev env uses, where the cluster
#      is created by `forge cluster up` and so is never a Bundle.clusters
#      entry. kcl/lib/gateway.k's _is_local_cluster already treats this
#      prefix as the local-cluster signal; using a second, stricter rule
#      here would refuse the env forge itself scaffolds.
#
# A GKE / VKE / EKS context satisfies neither, which is the load-bearing
# half: a cloud env can never declare itself local to keep direct apply.
_is_forge_managed_context = lambda ctx: str, clusters: [any] -> bool {
    _declared = any c in clusters {
        c.provider == "k3d" and c.context == ctx
    }
    bool(_declared or ctx.startswith("k3d-"))
}

# The targeted contexts a declared lifecycle cannot account for. Empty => the
# declaration is true of every cluster this env applies to.
_unmanaged_contexts = lambda clusters: [any], workloads: [any], databases: [any], \
                             cluster_target: any, gateways: [any], http_routes: [any], \
                             grpc_routes: [any], helm_charts: [any], manifests: [any], \
                             generated: [any], rendered_secrets: [any], ml_stacks: [any], observability: any -> [str] {
    [c for c in _targeted_contexts(workloads, databases, cluster_target, gateways, \
            http_routes, grpc_routes, helm_charts, manifests, generated, rendered_secrets, ml_stacks, observability) \
        if not _is_forge_managed_context(c, clusters)]
}

# The env's primary cluster target: declared, else the target of the first
# cluster-bound workload (so an env whose workloads all bind one cluster
# need not name it twice), else none.
_primary_target = lambda b: Bundle -> any {
    _bound = [w.runtime.target for w in b.workloads if w.runtime and w.runtime.type == "cluster"]
    b.cluster_target if b.cluster_target else (_bound[0] if _bound else Undefined)
}

# ---------------------------------------------------------------------------
# Probe policy (ADR 0002 §5), in ONE place.
#
# A SERVICE that forge BUILDS serves /readyz + /healthz through serverkit, so
# the lowering writes that probe into the spec EXPLICITLY — paths and port —
# unless the author declared one. A forge-built OPERATOR that declares ports
# gets the same: its subcommand runs the manager under serverkit.Run, which
# serves /healthz + /readyz on the process PORT (its http port) whatever it
# mounts. With no ports there is no listener to name, so none is written. A CR on the wire is then self-describing:
# the hosted platform, the CLI renderer and a human reading the record all
# see the same probe, and nothing is inferred downstream. A third-party
# image (no build) gets none here: forge cannot know it serves /readyz, and
# Go's WorkloadSpec.EffectiveProbes gives a service with ports TCP on its
# first one. A worker or job gets none unless it declares one.
# ---------------------------------------------------------------------------
#
# The default reads the SAME config the process does: serverkit serves its
# probes on the paths in LIVENESS_PATHS / READINESS_PATHS (the scaffold's
# liveness_paths / readiness_paths fields, default /healthz and /readyz) and
# on the port in PORT, so the default probes the first path of each on that
# port, read from the workload's own env. The pod's probe and the process's
# route cannot drift apart.
_default_probes = lambda w: any -> any {
    _ready = _probe_path(w, "READINESS_PATHS", "/readyz")
    w.probes if w.probes else (_TProbes {
        # startupPath = readiness holds liveness off until the server is
        # ready, for the whole startup-dependency wait (the database connect
        # retries for up to DB_CONNECT_TIMEOUT). The window is v1alpha1's
        # DefaultStartupFailureThreshold.
        startupPath = _ready
        readinessPath = _ready
        livenessPath = _probe_path(w, "LIVENESS_PATHS", "/healthz")
        port = _probe_port(w)
    } if w.build and (w.kind == "service" or (w.kind == "operator" and w.ports)) else Undefined)
}

# A plain string env value of the workload, or "" (unset, or a reference
# the lowering cannot read: a secret, a field ref).
_env_str = lambda w: any, name: str -> str {
    _v = (w.env or {})[name] if name in (w.env or {}) else None
    _v if typeof(_v) == "str" else ""
}

# The first path of a comma-separated probe path list in env `name` — what
# serverkit.ProbePathList parses — else the default.
_probe_path = lambda w: any, name: str, default: str -> str {
    _paths = [_p.strip() for _p in _env_str(w, name).split(",") if _p.strip()]
    _paths[0] if _paths else default
}

# The port a default probe targets: the process's PORT when the workload
# sets it, else its http port.
_probe_port = lambda w: any -> int {
    _p = _env_str(w, "PORT")
    int(_p) if _p and _p.isdigit() else _http_port(w)
}

# The port a default probe targets: the one named `http`, else the first,
# else pkg/deploy's DefaultServicePort (a service with no ports is given
# `http` :8080 by the renderer).
_http_port = lambda w: any -> int {
    _named = [p.port for p in (w.ports or []) if p.name == "http"]
    _named[0] if _named else ((w.ports or [])[0].port if w.ports else 8080)
}

# ---------------------------------------------------------------------------
# Env: the authoring map -> the wire's list, one channel per entry.
# ---------------------------------------------------------------------------

# The channel of one env value, by its declared type.
_channel = lambda v: any -> str {
    "value" if typeof(v) == "str" else {
        "SecretRef" = "secretRef"
        "ConfigMapRef" = "configMapRef"
        "FieldRef" = "fieldRef"
        "ManagedSecret" = "managedSecret"
        "DatabaseRef" = "databaseRef"
        "WorkloadURL" = "workloadURL"
        "IdentityRef" = "identityRef"
        # _bucket_resolve lowers every BucketRef but a hosted referrer's of a
        # hosted bucket, which stays one and rides the wire as bucketRef.
        "BucketRef" = "bucketRef"
        # _llm_resolve lowers every LLMRef before this (a hosted one to a
        # blank literal the platform fills); named for the pre-lowering checks.
        "LLMRef" = "llmRef"
        # _email_resolve lowers every EmailRef but a hosted referrer's of a
        # hosted Email, which stays one and rides the wire as emailRef.
        "EmailRef" = "emailRef"
        # _kvs_resolve lowers every KeyValueStoreRef but one to a store forge
        # or the platform runs (forge.OnCluster, forge.OnHosted), which stays
        # one and rides the wire as keyValueStoreRef.
        "KeyValueStoreRef" = "keyValueStoreRef"
    }[typeof(v)]
}

# One map entry -> one tiers.EnvVar, lowered for the referrer's runtime
# `rt`: a hosted referrer lowers a config-projected secret to its store key
# as a managedSecret and KEEPS a WorkloadURL; every other referrer resolves
# the WorkloadURL, through its cluster's host gateway when it is a pod.
_env_var = lambda name: str, v0: any, where: str, rt: any, bundle: Bundle -> any {
    hosted = rt.type == "hosted"
    v = _idn_resolve(v0, where, rt, bundle) if typeof(v0) == "IdentityRef" else (_bucket_resolve(v0, where, rt, bundle) if typeof(v0) == "BucketRef" else (_llm_resolve(name, v0, where, rt, bundle) if typeof(v0) == "LLMRef" else (_email_resolve(v0, where, rt, bundle) if typeof(v0) == "EmailRef" else (_kvs_resolve(v0, where, rt, bundle) if typeof(v0) == "KeyValueStoreRef" else v0))))
    _c = _channel(v)
    _TEnvVar {
        name = name
        if _c == "value":
            value = v
        if _c == "secretRef" and hosted and v.store_key:
            managedSecret = _TManagedSecretRef {name = v.store_key, optional = v.optional if v.optional else Undefined}
        if _c == "secretRef" and not (hosted and v.store_key):
            secretRef = _TSecretKeyRef {name = v.name, key = v.key, optional = v.optional if v.optional else Undefined}
        if _c == "configMapRef":
            configMapRef = _TConfigMapKeyRef {name = v.name, key = v.key}
        if _c == "fieldRef":
            fieldRef = _TFieldRef {fieldPath = v.path}
        if _c == "managedSecret":
            managedSecret = _TManagedSecretRef {name = v.name, optional = v.optional if v.optional else Undefined}
        if _c == "databaseRef":
            databaseRef = _TDatabaseRef {name = v.name, key = v.key if v.key else Undefined, pooled = True if v.pooled else Undefined}
        if _c == "bucketRef":
            bucketRef = _TBucketRef {name = v.name, key = v.key}
        if _c == "emailRef":
            emailRef = _TEmailRef {name = v.name, key = v.key}
        if _c == "keyValueStoreRef":
            keyValueStoreRef = _TKeyValueStoreRef {name = v.name, key = v.key}
        if _c == "workloadURL" and hosted:
            workloadURL = _TWorkloadURLRef {name = _require_hosted_url_target(v.name, where, bundle)}
        if _c == "workloadURL" and not hosted:
            value = _require_workload_url(v.name, where, bundle, rt.target.host_gateway if rt.type == "cluster" else "localhost")
    }
}

# A BucketRef as the value its referrer reads: a literal, or (a BucketOnS3
# credential, a host MinIO's generated root credential) the SecretRef /
# ManagedSecret it declares, which then lowers through its own channel
# above. A compose MinIO is reached through the cluster's host gateway from
# a pod, on localhost from a host process and by its compose service from a
# compose container (_bucket_minio_endpoint); a host MinIO (`infra` set)
# binds 127.0.0.1, so only a host process reaches it; a hosted workload
# reaches neither. A bucket on forge.OnHosted is the
# reverse: only the control plane knows its real name and key, so a hosted
# referrer KEEPS the BucketRef (the wire's bucketRef, read from the Secret
# the platform writes) and any other referrer is refused.
_bucket_resolve = lambda v: any, where: str, rt: any, bundle: Bundle -> any {
    _bs = [b for b in bundle.buckets if b.name == v.name]
    assert _bs, "${where}: forge.BucketRef names bucket '${v.name}', which this environment does not declare. Declared buckets: ${[b.name for b in bundle.buckets]}. Declare it in Bundle.buckets (forge.Bucket)"
    _b = _bs[0]
    assert not (_b.runtime.type == "minio" and rt.type == "hosted"), \
        "${where}: forge.BucketRef '${v.name}' is on forge.BucketOnMinIO, the env's local MinIO, which a hosted workload cannot reach. Bind the bucket to forge.BucketOnS3 in this env"
    assert not (_b.runtime.type == "hosted" and rt.type != "hosted"), \
        "${where}: forge.BucketRef '${v.name}' is on forge.OnHosted, whose credential only exists in the control plane's namespace, so a workload on the ${rt.type} runtime cannot read it. Run the referrer on forge.OnHosted {}, or bind the bucket to forge.BucketOnS3 in this env"
    _host_minio = _b.runtime.infra if _b.runtime.type == "minio" else ""
    assert not _host_minio or rt.type == "host", \
        "${where}: forge.BucketRef '${v.name}' is on the host MinIO '${_host_minio}' (forge.HostInfra), which listens on 127.0.0.1 of this machine, so a workload on the ${rt.type} runtime cannot reach it. Run the referrer on forge.OnHost {}, or bind the bucket to the compose MinIO (forge.BucketOnMinIO {port = ...} + forge.minio_workload) in this env"
    _val = v if _b.runtime.type == "hosted" else (_bucket_host_minio_values(_b, _bucket_host_minios(_b, bundle.infra)[0]) if _host_minio else (_bucket_minio_values(_b, _bucket_minio_endpoint(_b, v.name, where, rt, bundle)) if _b.runtime.type == "minio" else _bucket_s3_values(_b)))[v.key]
    assert not (rt.type == "hosted" and typeof(_val) == "SecretRef"), \
        "${where}: forge.BucketRef '${v.name}' ${v.key} is a forge.SecretRef, a Kubernetes Secret a hosted workload cannot read. Use forge.ManagedSecret {name = ...} on the bucket's forge.BucketOnS3 (the env's secret store: `forge secret set --env <env> <NAME>`)"
    _val
}

# A compose workload's BucketRefs as compose process env. The compose
# process reads only literals, so a credential the bucket declares as a
# forge.SecretRef / forge.ManagedSecret is refused rather than dropped.
_compose_bucket_env = lambda w: any, rt: any, bundle: Bundle -> {str:str} {
    _vals = {k: _bucket_resolve(v, "workload '${w.name}' env ${k}", rt, bundle) for k, v in w.env if typeof(v) == "BucketRef"}
    _refs = [k for k, v in _vals if typeof(v) != "str"]
    assert not _refs, "workload '${w.name}' env ${_refs}: a forge.BucketRef credential that is a secret reference cannot reach a compose container, whose environment is literals. Run the referrer on forge.OnHost {} or forge.OnCluster, or bind the bucket to forge.BucketOnMinIO in this env"
    _vals
}

# An LLMRef as the value its referrer reads. On forge.OnHosted (Reliant's
# gateway) only the control plane knows the env's key, so a hosted referrer
# gets a BLANK literal under the variable's canonical name and the platform's
# workload operator fills it, the way it fills the OTLP variables; any other
# referrer is refused. On a forge.LLMEndpoint it is the declared URL, or the
# credential as the reference it declares, lowered through its own channel.
_llm_resolve = lambda name: str, v: any, where: str, rt: any, bundle: Bundle -> any {
    _l = bundle.llm
    assert _l, "${where}: forge.LLMRef needs Bundle.llm (forge.LLM): there is no LLM to read ${v.key} from. Declare `llm = forge.LLM {runtime = forge.OnHosted {}}` (Reliant's gateway) or a forge.LLMEndpoint"
    _hosted_llm = _l.runtime.type == "hosted"
    assert not (_hosted_llm and rt.type != "hosted"), \
        "${where}: forge.LLM is on forge.OnHosted, Reliant's gateway, whose per-env key only the platform hands to a workload it runs, so a workload on the ${rt.type} runtime cannot read it. Run the referrer on forge.OnHosted {}, or bind the LLM to forge.LLMEndpoint {base_url = ..., api_key = ...} in this env"
    _canonical = name in LLM_ENV_KEYS and LLM_ENV_KEYS[name] == v.key
    assert not _hosted_llm or _canonical, \
        "${where}: on forge.OnHosted the platform fills the LLM's variables BY NAME, so forge.LLMRef {key = \"${v.key}\"} must sit under ${[k for k, x in LLM_ENV_KEYS if x == v.key]}. Use `env = forge.llm_env()`"
    _internal = [] if _hosted_llm or rt.type != "hosted" else [u for u in [_l.runtime.base_url, _l.runtime.openai_base_url] if u and _llm_url_is_internal(u)]
    assert not _internal, \
        "${where}: forge.LLMEndpoint ${_internal} names a host that is not a public DNS name (an IP literal in any spelling, IPv4 or IPv6, or an internal name), and from Reliant's network such a host may be the platform's, not yours, so a hosted workload may not send it requests or its key. Point the endpoint at a public https:// URL by its DNS name, or use forge.OnHosted {} for Reliant's gateway"
    # A hosted workload's endpoint is across the internet, and its client
    # sends the key in every request: plaintext http:// would hand the
    # credential to anyone on the path.
    _plaintext = [] if _hosted_llm or rt.type != "hosted" else [u for u in [_l.runtime.base_url, _l.runtime.openai_base_url] if u and not u.startswith("https://")]
    assert not _plaintext, \
        "${where}: forge.LLMEndpoint ${_plaintext} is plaintext http://, and a hosted workload sends the endpoint's key in every request, so anyone on the path could read it. Point the endpoint at an https:// URL, or use forge.OnHosted {} for Reliant's gateway"
    _val = "" if _hosted_llm else _llm_endpoint_values(_l.runtime)[v.key]
    assert not (rt.type == "hosted" and typeof(_val) == "SecretRef"), \
        "${where}: forge.LLMEndpoint.api_key is a forge.SecretRef, a Kubernetes Secret a hosted workload cannot read. Use forge.ManagedSecret {name = ...} (the env's secret store: `forge secret set --env <env> <NAME>`), or forge.OnHosted {} for Reliant's gateway"
    _val
}

# A compose workload's LLMRefs as compose process env: literals only, so a
# credential declared as a secret reference is refused rather than dropped.
# The compose file can still read a forge.ManagedSecret key itself: the
# env's local store is the base of the compose process env, under each
# value's store name, so the file names it as `${NAME}`.
_compose_llm_env = lambda w: any, rt: any, bundle: Bundle -> {str:str} {
    _vals = {k: _llm_resolve(k, v, "workload '${w.name}' env ${k}", rt, bundle) for k, v in w.env if typeof(v) == "LLMRef"}
    _refs = [k for k, v in _vals if typeof(v) != "str"]
    _store = [v.name for _, v in _vals if typeof(v) == "ManagedSecret"]
    _read = "$" + "{" + (_store[0] if _store else "<NAME>") + "}"
    assert not _refs, "workload '${w.name}' env ${_refs}: a forge.LLMEndpoint credential that is a secret reference cannot reach a compose container, whose environment is literals. Keep the URLs (`env = {k: v for k, v in forge.llm_env() if not k.endswith(\"_API_KEY\")}`) and have the compose file read the key from the store, which is in the compose process env under its store name: `OPENAI_API_KEY: ${_read}`. Or run the referrer on forge.OnHost {} or forge.OnCluster"
    _vals
}

# An EmailRef as the value its referrer reads: a literal, or (an
# EmailOnSMTP credential) the SecretRef / ManagedSecret it declares, which
# then lowers through its own channel above. The env's Mailpit binds
# 127.0.0.1, so only a host process reaches it. An Email on forge.OnHosted is
# the reverse: only the control plane holds its submission credential, so a
# hosted referrer KEEPS the EmailRef (the wire's emailRef, read from the
# Secret the platform writes) and any other referrer is refused. A hosted
# referrer of an EmailOnSMTP reads its declared values like any other, and
# its spec names the server (smtpServers, _smtp_servers) so the platform
# opens SMTP egress to it: on a submission port only, 587 or 465, never 25.
# A control plane that does not open that egress yet refuses the deploy
# (release.CapabilityOpensSMTPSubmissionEgress).
_email_resolve = lambda v: any, where: str, rt: any, bundle: Bundle -> any {
    _es = [e for e in bundle.emails if e.name == v.name]
    assert _es, "${where}: forge.EmailRef names email '${v.name}', which this environment does not declare. Declared emails: ${[e.name for e in bundle.emails]}. Declare it in Bundle.emails (forge.Email)"
    _e = _es[0]
    _rtype = _email_rt(_e)
    assert not (_rtype == "hosted" and rt.type != "hosted"), \
        "${where}: forge.EmailRef '${v.name}' is on forge.OnHosted, whose credential only exists in the control plane's namespace, so a workload on the ${rt.type} runtime cannot read it. Run the referrer on forge.OnHosted {}, or bind the Email to forge.EmailOnSMTP in this env"
    assert not (_rtype == "smtp" and rt.type == "hosted" and _e.runtime.port not in _SMTP_SUBMISSION_PORTS), \
        "${where}: forge.EmailRef '${v.name}' is on forge.EmailOnSMTP port ${_e.runtime.port if _rtype == 'smtp' else ''} and is read by a workload on forge.OnHosted, which sends mail only by submission: port 587 (tls = \"starttls\") or 465 (tls = \"implicit\"), never 25. Use your provider's submission port, or bind the Email to forge.OnHosted {} in this env (Reliant delivers it)"
    assert _rtype != "mailpit" or rt.type == "host", \
        "${where}: forge.EmailRef '${v.name}' is on forge.EmailOnMailpit, the env's Mailpit, which listens on 127.0.0.1 of this machine, so a workload on the ${rt.type} runtime cannot reach it. Run the referrer on forge.OnHost {}, or bind the Email to forge.EmailOnSMTP in this env"
    assert _e.domain, \
        "${where}: forge.EmailRef '${v.name}' names a forge.Email with no domain, so there is no From address to send app mail as. Set domain = \"mail.example.com\" (a domain you own) on the Email"
    v if _rtype == "hosted" else (_email_mailpit_values(_e, _email_mailpits(_e, bundle.infra)[0].port) if _rtype == "mailpit" else _email_smtp_values(_e))[v.key]
}

# The SMTP submission ports a hosted workload may reach
# (v1alpha1.SMTPSubmissionPorts).
_SMTP_SUBMISSION_PORTS = [587, 465]

# The SMTP servers a hosted workload sends through: every forge.EmailOnSMTP
# its env names, once per host and port, as the spec's smtpServers (the
# platform opens egress to exactly these). Empty off forge.OnHosted, where
# egress is the namespace's policy and the spec is unchanged.
_smtp_servers = lambda w: any, rt: any, bundle: Bundle -> [{str:}] {
    _names = [v.name for _, v in w.env if typeof(v) == "EmailRef"] if rt.type == "hosted" and w.env else []
    _servers = {"${e.runtime.host}:${e.runtime.port}": {host = e.runtime.host, port = e.runtime.port} for e in bundle.emails if e.name in _names and _email_rt(e) == "smtp"}
    [s for _, s in _servers]
}

# A compose workload's EmailRefs as compose process env. The compose
# process reads only literals, so a credential the Email declares as a
# forge.SecretRef / forge.ManagedSecret is refused rather than dropped.
_compose_email_env = lambda w: any, rt: any, bundle: Bundle -> {str:str} {
    _vals = {k: _email_resolve(v, "workload '${w.name}' env ${k}", rt, bundle) for k, v in w.env if typeof(v) == "EmailRef"}
    _refs = [k for k, v in _vals if typeof(v) != "str"]
    assert not _refs, "workload '${w.name}' env ${_refs}: a forge.EmailOnSMTP credential that is a secret reference cannot reach a compose container, whose environment is literals. Run the referrer on forge.OnHost {} or forge.OnCluster"
    _vals
}

# A KeyValueStoreRef as the value its referrer reads. The dev compose Valkey
# publishes on loopback, so a host process reads it on 127.0.0.1 and a
# compose container of the same compose project by its service name; nothing
# else reaches it. A forge.KeyValueStoreExternal is one URL, the reference it
# declares, which then lowers through its own channel above. A store forge
# renders (forge.OnCluster) or the platform runs (forge.OnHosted) KEEPS the
# reference (the wire's keyValueStoreRef, read from its credential Secret
# forge-kvs-<name>), and only a referrer beside it reaches it: a pod in the
# same cluster and namespace, a hosted workload.
_kvs_resolve = lambda v: any, where: str, rt: any, bundle: Bundle -> any {
    _ss = [s for s in bundle.key_value_stores if s.name == v.name]
    assert _ss, "${where}: forge.KeyValueStoreRef names key-value store '${v.name}', which this environment does not declare. Declared key-value stores: ${[s.name for s in bundle.key_value_stores]}. Declare it in Bundle.key_value_stores (forge.KeyValueStore)"
    _s = _ss[0]
    _st = _s.runtime.type
    assert _st != "compose" or rt.type in ["host", "compose"], \
        "${where}: forge.KeyValueStoreRef '${v.name}' is on forge.KeyValueStoreOnCompose, the env's dev Valkey, which listens on 127.0.0.1 of this machine, so a workload on the ${rt.type} runtime cannot reach it. Run the referrer on forge.OnHost {} or in the Valkey's compose project, or bind the store to forge.KeyValueStoreExternal {url = ...} in this env"
    assert _st != "hosted" or rt.type == "hosted", \
        "${where}: forge.KeyValueStoreRef '${v.name}' is on forge.OnHosted, whose credential only exists in the platform's namespace, so a workload on the ${rt.type} runtime cannot read it. Run the referrer on forge.OnHosted {}, or bind the store to forge.KeyValueStoreExternal {url = ...} in this env"
    _at = "${_s.runtime.target.cluster}/${_s.namespace or _s.runtime.target.namespace}" if _st == "cluster" else ""
    _from = "${rt.target.cluster}/${rt.target.namespace}" if rt.type == "cluster" else ""
    assert _st != "cluster" or _at == _from, \
        "${where}: forge.KeyValueStoreRef '${v.name}' is on forge.OnCluster in ${_at} (cluster/namespace), and its Service and credential Secret are reached only from a pod in that namespace; this referrer runs on the ${rt.type} runtime${' in ' + _from if _from else ''}. Run the referrer there, or bind the store to forge.KeyValueStoreExternal {url = ...} in this env"
    assert _st != "external" or v.key == "url", \
        "${where}: forge.KeyValueStoreRef '${v.name}' names key '${v.key}', but the store is on forge.KeyValueStoreExternal, which is one URL: reference `url` alone (`{<PREFIX>_URL = forge.KeyValueStoreRef {name = \"${v.name}\"}}`), not forge.key_value_store_env"
    assert not (_st == "external" and rt.type == "hosted" and typeof(_s.runtime.url) == "SecretRef"), \
        "${where}: forge.KeyValueStoreRef '${v.name}' url is a forge.SecretRef, a Kubernetes Secret a hosted workload cannot read. Use forge.ManagedSecret {name = ...} on the store's forge.KeyValueStoreExternal (the env's secret store: `forge secret set --env <env> <NAME>`)"
    _a = _kvs_compose_address(_s, v.name, where, rt, bundle) if _st == "compose" else {}
    v if _st in ["cluster", "hosted"] else (_s.runtime.url if _st == "external" else _kvs_compose_values(_s, _a.host, _a.port)[v.key])
}

# Where a referrer dials the dev compose Valkey: 127.0.0.1 and the published
# port from a host process; the compose service on its container port from a
# container of the same compose project (a referrer in another compose file,
# or on the other side of `shared`, has no network to it, so it is refused).
_kvs_compose_address = lambda s: any, name: str, where: str, rt: any, bundle: Bundle -> {str:} {
    _svc = s.runtime.service
    _vw = [w for w in bundle.workloads if w.name == _svc and w.runtime and w.runtime.type == "compose"]
    _vrt = _vw[0].runtime if _vw else Undefined
    _compose = rt.type == "compose"
    _theirs = "${_vrt.file}${', shared' if _vrt.shared else ''}" if _vrt else "no compose file"
    _mine = "${rt.file}${', shared' if rt.shared else ''}" if _compose else ""
    assert not _compose or (_vrt and _mine == _theirs), \
        "${where}: forge.KeyValueStoreRef '${name}' is on the Valkey compose service '${_svc}', which a compose container reaches only from the same compose project (${_theirs}); this one runs from ${_mine}. Run the referrer in the Valkey's compose file, or on forge.OnHost {}"
    {"host": _svc, "port": _VALKEY_CONTAINER_PORT} if _compose else {"host": "127.0.0.1", "port": s.runtime.port}
}

# A compose workload's KeyValueStoreRefs as compose process env. The compose
# process reads only literals, so a store forge.KeyValueStoreExternal names
# by reference is refused rather than dropped.
_compose_kvs_env = lambda w: any, rt: any, bundle: Bundle -> {str:str} {
    _vals = {k: _kvs_resolve(v, "workload '${w.name}' env ${k}", rt, bundle) for k, v in w.env if typeof(v) == "KeyValueStoreRef"}
    _refs = [k for k, v in _vals if typeof(v) != "str"]
    assert not _refs, "workload '${w.name}' env ${_refs}: a forge.KeyValueStoreExternal url is a secret reference, which cannot reach a compose container, whose environment is literals. Run the referrer on forge.OnHost {} or forge.OnCluster, or bind the store to forge.KeyValueStoreOnCompose in this env"
    _vals
}

# The S3 API of a bucket's dev MinIO as its referrer reaches it. A pod goes
# through its cluster's host gateway to the published port, and a host
# process to localhost. A compose container's localhost is the container
# itself, so it dials the MinIO compose service on the network they share,
# at the API port inside the container (the scaffolded docker-compose.yml
# serves it on :9000). That network exists only for a referrer in the same
# compose project, so a referrer in another compose file, or on the other
# side of `shared`, is refused.
_MINIO_CONTAINER_API_PORT = 9000

_bucket_minio_endpoint = lambda b: any, name: str, where: str, rt: any, bundle: Bundle -> str {
    _svc = b.runtime.service
    _mw = [w for w in bundle.workloads if w.name == _svc and w.runtime and w.runtime.type == "compose"]
    _mrt = _mw[0].runtime if _mw else Undefined
    _compose = rt.type == "compose"
    _theirs = "${_mrt.file}${', shared' if _mrt.shared else ''}" if _mrt else "no compose file"
    _mine = "${rt.file}${', shared' if rt.shared else ''}" if _compose else ""
    assert not _compose or (_mrt and _mine == _theirs), \
        "${where}: forge.BucketRef '${name}' is on the MinIO compose service '${_svc}', which a compose container reaches only from the same compose project (${_theirs}); this one runs from ${_mine}. Run the referrer in the MinIO's compose file, or on forge.OnHost {}"
    "http://${_svc}:${_MINIO_CONTAINER_API_PORT}" if rt.type == "compose" else "http://${rt.target.host_gateway if rt.type == 'cluster' else 'localhost'}:${b.runtime.port}"
}

# ---------------------------------------------------------------------------
# Derived env: the values forge writes for a key the author left unset.
#
# An author's own value always wins, so each of these is a DEFAULT, never an
# override. "Unset" means absent or an empty literal: an empty
# OTEL_SERVICE_NAME or GOMEMLIMIT means "no value" to the process reading it,
# and a reference (SecretRef, ...) counts as set whatever it resolves to.
#
#   OTEL_SERVICE_NAME — the workload's name. A project-wide default
#     ("unknown", or the project name) files every workload's spans,
#     metrics and errors under ONE service, which is exactly the attribution
#     an incident needs and loses. The workload name is unique per env by
#     construction. Every runtime that runs a process (host, cluster,
#     hosted) gets it; a tool and a build-only artifact run none.
#
#   OTEL_RESOURCE_ATTRIBUTES — the resource every signal is filed under:
#     deployment.environment.name=<Bundle.env>, service.namespace=<project>,
#     service.version=<Bundle.release>, each key omitted when its source is
#     empty (forge reports only what it knows). The runtime merges it into
#     its OpenTelemetry resource, and the environment name is how a backend
#     tells staging's spans from prod's. Same runtimes as OTEL_SERVICE_NAME.
#     ALL-OR-NOTHING: an author's value is kept whole, never spliced into,
#     because merging keys into a string they wrote would rewrite it. Values
#     are percent-encoded (W3C baggage), so a `,` or `=` in a project or env
#     name cannot split an attribute.
#
#   GOMEMLIMIT — for a Go process in a container with a memory limit (a
#     cluster or hosted runtime), `go_memory_limit_percent` of that limit,
#     rounded down to whole MiB. The Go runtime does not read its cgroup
#     limit: left alone, its heap grows toward GOGC's target and the kernel
#     OOM-kills the pod before the collector feels any pressure. Just below
#     the limit, the collector works harder instead. Not derived when the
#     author sets GOMEMLIMIT or GOGC: a workload that tunes its own GC owns
#     all of it. Not derived on host or compose: there is no container limit
#     to derive it from.
# ---------------------------------------------------------------------------

# The default `go_memory_limit_percent` for a workload forge builds with
# forge.GoBuild.
DEFAULT_GO_MEMORY_LIMIT_PERCENT: int = 90

_RUNS_A_PROCESS = ["host", "cluster", "hosted", "external"]
_HAS_MEMORY_LIMIT = ["cluster", "hosted"]
_MIB = 1048576

# Whether the author set env key k: present, and not an empty literal.
_env_set = lambda env: {str:}, k: str -> bool {
    k in env and not (typeof(env[k]) == "str" and env[k] == "")
}

# The workload's go_memory_limit_percent: declared, else the GoBuild default,
# else 0 (forge cannot see that a ShellBuild, sibling image or third-party
# image is a Go binary).
_go_memory_limit_percent = lambda w: any -> int {
    w.go_memory_limit_percent if w.go_memory_limit_percent != Undefined and w.go_memory_limit_percent != None \
        else (DEFAULT_GO_MEMORY_LIMIT_PERCENT if w.build and w.build.type == "go" else 0)
}

# The container memory limit the renderer applies: the declared limit, else
# the request (v1alpha1.Resources.WithDefaults sets an unset limit to the
# request), else the default request.
_memory_limit_bytes = lambda w: any -> int {
    _r = w.resources if w.resources else _TResources {}
    _r.memoryLimitBytes if _r.memoryLimitBytes else _r.memoryRequestBytes
}

# GOMEMLIMIT for w on runtime rt, or "" when none is derived.
_gomemlimit = lambda w: any, rt: any -> str {
    _env = w.env if w.env else {}
    _pct = _go_memory_limit_percent(w)
    _mib = _memory_limit_bytes(w) * _pct // 100 // _MIB if _pct > 0 and rt.type in _HAS_MEMORY_LIMIT else 0
    "${_mib}MiB" if _mib > 0 and not _env_set(_env, "GOMEMLIMIT") and not _env_set(_env, "GOGC") else ""
}

# A resource-attribute value, percent-encoded so it cannot split the list.
_otel_encode = lambda v: str -> str {
    v.replace("%", "%25").replace(",", "%2C").replace("=", "%3D").replace(" ", "%20")
}

# OTEL_RESOURCE_ATTRIBUTES for the bundle: only the keys whose source is set.
# service.namespace is the project, which Bundle requires.
_otel_resource_attributes = lambda bundle: Bundle -> str {
    ",".join(
        (["deployment.environment.name=${_otel_encode(bundle.env)}"] if bundle.env else []) \
        + ["service.namespace=${_otel_encode(bundle.project)}"] \
        + (["service.version=${_otel_encode(bundle.release)}"] if bundle.release else [])
    )
}

# ---------------------------------------------------------------------------
# Observability: the typed destination (Bundle.observability).
#
# Apps export OTLP to a LOCAL endpoint and never learn the backend. What that
# endpoint is depends on the runtime the workload is bound to:
#
#   host     the local collector's loopback port (Observability.local_port);
#            the env's compose collector stores locally or forwards to
#            `destination`
#   cluster  the node-local Service of the agent DaemonSet forge renders
#            (an ObservabilityAgent record, expanded in Go)
#   hosted   NONE. The platform runs its own agent and injects the endpoint;
#            forge states only the protocol and the signals that are off
#
# An env that declares no `observability` (or enabled = False) exports
# nothing: no endpoint is injected, so the runtime's export stays off.
# ---------------------------------------------------------------------------

_obs_on = lambda b: Bundle -> bool {
    bool(b.observability and b.observability.enabled)
}

# The opt-out vocabulary. `enabled = False` opts out of all of it. These are
# the keys of the release shape's observability_policy and, joined, the value
# of the platform's namespace label.
OBS_CATEGORIES = ["browser", "logs", "metadata", "metrics", "profiles", "traces"]

# The categories the author explicitly opted out of, sorted. Profiles counts
# only when set False: unset follows where the store is (off in a cluster by
# default), which is not an opt-out. [] = nothing opted out.
_obs_category_off = lambda s: any, c: str -> bool {
    (c == "traces" and not s.traces) or (c == "metrics" and not s.metrics) or (c == "logs" and not s.logs) or (c == "metadata" and not s.metadata) or (c == "browser" and not s.browser) or (c == "profiles" and s.profiles == False)
}
_obs_disabled = lambda b: Bundle -> [str] {
    _s = b.observability.signals if b.observability else Undefined
    ([] if not b.observability else (OBS_CATEGORIES if not b.observability.enabled else [c for c in OBS_CATEGORIES if _obs_category_off(_s, c)]))
}

# The author EXPLICITLY switched hosted sites' edge request logs off
# (ObservabilitySignals.edge = False). Rendered as `edge_logs: false` on each
# hosted frontend only then, so an env that keeps them renders as before.
# `Observability {enabled = False}` alone is the IMPLICIT opt-out: it renders
# nothing here, and the Go side sends it only to a control plane that honours
# it (deploytarget.HostedWorkload.EdgeLogsOffIfHonoured), so an env that
# deployed before the field never starts being refused.
_obs_edge_off = lambda b: Bundle -> bool {
    bool(b.observability) and not b.observability.signals.edge
}

# Browser telemetry is off: the author disabled it, or everything.
_obs_browser_off = lambda b: Bundle -> bool {
    bool(b.observability) and (not b.observability.enabled or not b.observability.signals.browser)
}

# The env is opted in to session replay, so the platform keeps replay events:
# observability is on and either the deprecated env-wide signals.replay is
# set or a frontend switched replay on with telemetry.replay. A frontend's
# switch counts only while browser telemetry is on: with it off, nothing
# records (see _runtime_config_declared), so nothing is opted in for it.
_obs_replay_opted_in = lambda b: Bundle -> bool {
    _obs_on(b) and (b.observability.signals.replay \
        or (not _obs_browser_off(b) and any f in b.frontends { _frontend_replay_on(f) }))
}

# The frontend switched session replay on (BrowserTelemetry.replay).
_frontend_replay_on = lambda f: Frontend -> bool {
    bool(f.telemetry and f.telemetry.replay)
}

# The base URL of the collector on this machine, for host processes and
# frontend dev servers. "" when the env has none.
_obs_local_endpoint = lambda b: Bundle -> str {
    "http://127.0.0.1:${b.observability.local_port}" if _obs_on(b) and b.observability.local_port > 0 else ""
}

# The node-local agent Service, as a workload in the cluster dials it. Only an
# env with a destination has an agent: the local ClickStack publishes on
# loopback, which a cluster cannot reach, so without a destination a cluster
# workload exports nothing (telemetry off, no dangling endpoint).
_obs_agent_endpoint = lambda b: Bundle -> str {
    "http://${OTEL_AGENT_SERVICE}.${b.observability.agent.namespace}.svc.cluster.local:4318" if _obs_on(b) and b.observability.destination else ""
}

# Profiles. Unset `signals.profiles` follows where the store is: ON with the
# local ClickStack (no destination, and the env publishes a profiles collector
# on `profiles_port`), OFF otherwise. An explicit value always wins.
_obs_profiles_on = lambda b: Bundle -> bool {
    _o = b.observability
    _obs_on(b) and (bool(_o.signals.profiles) if _o.signals.profiles in [True, False] else (not _o.destination and _o.profiles_port > 0))
}

# The full URL host processes push profiles to: the local profiles collector,
# which is not ClickStack's (that one cannot write profiles), so the base
# endpoint will not do. "" with a destination: there the forwarder takes
# profiles at the base endpoint like every other signal.
_obs_profiles_local_endpoint = lambda b: Bundle -> str {
    "http://127.0.0.1:${b.observability.profiles_port}/v1development/profiles" if _obs_profiles_on(b) and not b.observability.destination and b.observability.profiles_port > 0 else ""
}

_OTLP_TRANSPORT_KEYS: [str] = [
    "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_PROTOCOL",
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
    "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL",
    "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
]

# An author who set the endpoint or protocol (for any signal) made the
# transport decision: the pair is derived whole or not at all, so a gRPC
# endpoint is never paired with our http/protobuf.
_otlp_transport_set = lambda env: {str:} -> bool {
    any k in _OTLP_TRANSPORT_KEYS { _env_set(env, k) }
}

# The OTEL_* keys the declaration derives for a workload on rt.
_obs_env = lambda rt: any, b: Bundle, env: {str:} -> {str:str} {
    _ep = _obs_agent_endpoint(b) if rt.type == "cluster" else (_obs_local_endpoint(b) if rt.type == "host" else "")
    _transport = not _otlp_transport_set(env)
    _sig = b.observability.signals if _obs_on(b) else Undefined
    _pep = _obs_profiles_local_endpoint(b) if rt.type == "host" else ""
    ({OTEL_EXPORTER_OTLP_ENDPOINT = _ep, OTEL_EXPORTER_OTLP_PROTOCOL = "http/protobuf"} if _obs_on(b) and _ep and _transport else {}) \
        | ({OTEL_EXPORTER_OTLP_PROTOCOL = "http/protobuf"} if _obs_on(b) and rt.type == "hosted" and _transport else {}) \
        | ({OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT = _pep} if _pep and _transport and not _env_set(env, "OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT") else {}) \
        | ({OTEL_SDK_DISABLED = "true"} if b.observability and not b.observability.enabled and not _env_set(env, "OTEL_SDK_DISABLED") else {}) \
        | ({OTEL_PROFILES_EXPORTER = "none"} if _sig and not _obs_profiles_on(b) and not _env_set(env, "OTEL_PROFILES_EXPORTER") else {}) \
        | ({OTEL_TRACES_EXPORTER = "none"} if _sig and not _sig.traces and not _env_set(env, "OTEL_TRACES_EXPORTER") else {}) \
        | ({OTEL_METRICS_EXPORTER = "none"} if _sig and not _sig.metrics and not _env_set(env, "OTEL_METRICS_EXPORTER") else {}) \
        | ({OTEL_LOGS_EXPORTER = "none"} if _sig and not _sig.logs and not _env_set(env, "OTEL_LOGS_EXPORTER") else {}) \
        | ({FORGE_PRODUCT_EVENTS = "off"} if _sig and not _sig.product_events and not _env_set(env, "FORGE_PRODUCT_EVENTS") else {}) \
        | _obs_sampler_env(b, env)
}

# HEAD sampling, in the SDK, so every service follows the root span's decision
# and a trace is whole or absent. Only a ratio below 1 is rendered (1 is the
# SDK's own default, parentbased_always_on) and an author's sampler wins whole:
# the sampler and its argument are a pair.
_obs_sampler_env = lambda b: Bundle, env: {str:} -> {str:str} {
    _r = b.observability.sampling.traces_ratio if _obs_on(b) else 1.0
    {
        OTEL_TRACES_SAMPLER = "parentbased_traceidratio"
        OTEL_TRACES_SAMPLER_ARG = str(_r)
    } if _r < 1.0 and b.observability.signals.traces and not _env_set(env, "OTEL_TRACES_SAMPLER") and not _env_set(env, "OTEL_TRACES_SAMPLER_ARG") else {}
}

# ---------------------------------------------------------------------------
# OTLP facts: the values a forge.OtlpRef names (kcl/telemetry.k
# OTLP_REF_KEYS), resolved per runtime. A Telemetry's OtlpPush.env remaps them
# into a system's own env keys, and forge.otlp_value interpolates them into a
# raw object. They name the same collectors the standard injection above does:
#
#   host     the local collector on 127.0.0.1:local_port (HTTP only: forge
#            does not know the local gRPC port)
#   cluster  Observability.telemetry_collector's endpoints when declared,
#            else the node agent's Service (rendered only with a destination)
#   hosted   none: the platform owns every endpoint
#
# A fact with no value on a runtime is "", and an env key bound to "" is left
# out, so an env with observability off is handed no endpoint at all.
# ---------------------------------------------------------------------------

_OTLP_SIGNAL_PATHS: {str:str} = {"traces_endpoint": "traces", "metrics_endpoint": "metrics", "logs_endpoint": "logs"}

_otlp_cluster_http = lambda o: any -> str {
    (o.telemetry_collector.otlp_http_endpoint or "") if o.telemetry_collector else \
        ("http://${OTEL_AGENT_SERVICE}.${o.agent.namespace}.svc.cluster.local:4318" if o.destination else "")
}

_otlp_cluster_grpc = lambda o: any -> str {
    (o.telemetry_collector.otlp_grpc_address or "") if o.telemetry_collector else \
        ("${OTEL_AGENT_SERVICE}.${o.agent.namespace}.svc.cluster.local:4317" if o.destination else "")
}

# The transport facts (endpoint, <signal>_endpoint, grpc_address, protocol,
# insecure) for a system on runtime type rt speaking protocol p.
_otlp_transport_fact = lambda key: str, o: any, rt: str, p: str -> str {
    _on = bool(o and o.enabled)
    _http = (_otlp_cluster_http(o) if rt == "cluster" else ("http://127.0.0.1:${o.local_port}" if rt == "host" and o.local_port > 0 else "")) if _on else ""
    _grpc = _otlp_cluster_grpc(o) if _on and rt == "cluster" else ""
    _base = _http if p == "http/protobuf" else ("http://${_grpc}" if _grpc else "")
    _facts = {
        "endpoint": _base
        "grpc_address": _grpc
        "protocol": p if _base else ""
        "insecure": ("false" if _base.startswith("https://") else "true") if _base else ""
    }
    ((_base.rstrip("/") + "/v1/" + _OTLP_SIGNAL_PATHS[key]) if _base and p == "http/protobuf" else _base) if key in _OTLP_SIGNAL_PATHS else _facts[key]
}

# The transport keys otlp_value can resolve with no workload in hand.
_OTLP_TRANSPORT_FACTS: [str] = ["endpoint", "traces_endpoint", "metrics_endpoint", "logs_endpoint", "grpc_address", "protocol", "insecure"]

otlp_value = lambda key: str, observability: any, cluster: str = "", protocol: str = "http/protobuf" -> str {
    """An OTLP fact (forge.OtlpRef's `key`) as a literal, for a raw object
    forge injects no env into (forge.Manifests):

        env = [{name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = forge.otlp_value("endpoint", _obs, "prod-hub")}]

    `cluster` non-empty resolves the cluster runtime's collector (the
    env's telemetry_collector, else forge's node agent); empty resolves the
    local collector `forge env up` runs. `protocol` is the one the system
    speaks ("grpc" makes `endpoint` the gRPC URL). "" when there is none (the
    env's observability is off, or the cluster has no collector).
    service_name, resource_attributes and the sampler are facts of a
    workload: write those literally.
    """
    assert key in _OTLP_TRANSPORT_FACTS, \
        "forge.otlp_value('${key}'): only the transport facts ${_OTLP_TRANSPORT_FACTS} resolve without a workload; write service_name, resource_attributes and the sampler literally"
    assert protocol in ["grpc", "http/protobuf"], "forge.otlp_value: protocol must be grpc or http/protobuf, got '${protocol}'"
    _otlp_transport_fact(key, observability, "cluster" if cluster else "host", protocol)
}

# Every OTLP fact for a Telemetry t whose service is svc, on runtime type rt.
_tel_fact = lambda key: str, t: any, svc: str, rt: str, b: Bundle -> str {
    _p = t.otlp.protocol if t.otlp else "http/protobuf"
    _ratio = t.otlp.sampler_ratio if t.otlp and t.otlp.sampler_ratio else (b.observability.sampling.traces_ratio if _obs_on(b) else 1.0)
    _own = {
        "service_name": svc
        "resource_attributes": _otel_resource_attributes(b) if t.scope == "project" else ""
        "traces_sampler": "parentbased_traceidratio" if _obs_on(b) else ""
        "traces_sampler_arg": str(_ratio) if _obs_on(b) else ""
    }
    _own[key] if key in _own else _otlp_transport_fact(key, b.observability, rt, _p)
}

# The service.name a workload's signals carry: its Telemetry's, else its name.
_tel_service_name = lambda w: any -> str {
    w.telemetry.service_name if w.telemetry and w.telemetry.service_name else w.name
}

# The env a workload's Telemetry adds (OtlpPush): the system's own keys, each
# a literal or a resolved fact, and the standard sampler at its own ratio.
# Only keys the author left unset, and never a fact with no value here.
_tel_env = lambda w: any, rt: any, b: Bundle, env: {str:} -> {str:str} {
    _o = w.telemetry.otlp if w.telemetry and w.telemetry.otlp else Undefined
    _svc = _tel_service_name(w)
    _vals = {k: (v if typeof(v) == "str" else _tel_fact(v.key, w.telemetry, _svc, rt.type, b)) for k, v in _o.env} if _o else {}
    _mapped = {k: v for k, v in _vals if v != "" and not _env_set(env, k)}
    _sampler = {
        OTEL_TRACES_SAMPLER = "parentbased_traceidratio"
        OTEL_TRACES_SAMPLER_ARG = str(_o.sampler_ratio)
    } if _o and _o.sampler_ratio and _obs_on(b) and not _env_set(env, "OTEL_TRACES_SAMPLER") and not _env_set(env, "OTEL_TRACES_SAMPLER_ARG") and "OTEL_TRACES_SAMPLER" not in _mapped and "OTEL_TRACES_SAMPLER_ARG" not in _mapped else {}
    _sampler | _mapped
}

# Workloads that ship their own OTLP logs while the env's collector already
# ships them: every line would be stored twice.
_logs_double_shipped = lambda workloads: [any], o: any -> [str] {
    [w.name for w in workloads if o and o.enabled and o.signals.logs and w.env and "OTEL_LOGS_EXPORTER" in w.env \
        and typeof(w.env["OTEL_LOGS_EXPORTER"]) == "str" and "otlp" in w.env["OTEL_LOGS_EXPORTER"]]
}

_cluster_targets = lambda target_sources: [any] -> [any] {
    [w.runtime.target for w in target_sources if w.runtime and w.runtime.type == "cluster" and w.kind != "tool"]
}

# The destination's credential reference: a bearer token file wins over a
# headers blob (the two are mutually exclusive in ObservabilityDestination).
_destination_secret = lambda o: any -> any {
    (_obs_token_secret(o) or o.destination.headers_secret) if o and o.destination else None
}

# The bearer-token Secret the node agent reads: the one the author named, else
# the one forge declares as a ControlPlaneSecret for a control-plane
# destination.
_obs_token_secret = lambda o: any -> any {
    (o.destination.token_secret or (ObservabilitySecretRef {
        name = OTEL_AGENT_TOKEN_SECRET
        key = CONTROL_PLANE_SECRET_KINDS["telemetry_token"][1]
    } if o.destination.token_from_control_plane else Undefined)) if o and o.destination else Undefined
}

# The credential Secret must be supplied wherever the agent will read it, or the
# DaemonSet never starts. Nothing to check without a cluster workload (no
# agent) or without a credential secret.
_headers_secret_supplied = lambda credential_sources: [any], o: any, required: [any], rendered: [any], delivered: [any] -> bool {
    _ref = _destination_secret(o)
    _need = bool(o and o.enabled and _ref and len(_cluster_targets(credential_sources)) > 0)
    (not _need) or any s in required { s.name == _ref.name and s.namespace == o.agent.namespace and _ref.key in s.keys } \
        or any s in rendered { s.name == _ref.name and s.namespace == o.agent.namespace and _ref.key in s.keys } \
        or any s in delivered { s.name == _ref.name and _cps_ns(s) == o.agent.namespace and _ref.key in CONTROL_PLANE_SECRET_KINDS[s.kind] }
}

# The refusal text, built only when the rule fires: a Bundle message is
# interpolated even when its condition holds, and an unset observability has
# no destination to name.
_headers_secret_msg = lambda o: any -> str {
    _ref = _destination_secret(o)
    _field = "token_secret" if o and o.destination and o.destination.token_secret else "headers_secret"
    ("Bundle.observability.destination.${_field} '${_ref.name}' (key '${_ref.key}') is not supplied for the node agent in namespace '${o.agent.namespace}'. Declare it so the deploy can check it: `required_secrets = [forge.ExternalSecret {name = \"${_ref.name}\", namespace = \"${o.agent.namespace}\", keys = [\"${_ref.key}\"]}]` for a Secret you provision out of band, a `rendered_secrets` entry in that namespace for a local env, or (for a token the control plane renews) `control_plane_secrets = [forge.ControlPlaneSecret {name = \"${_ref.name}\", namespace = \"${o.agent.namespace}\", cluster = <target>}]`") if _ref else ""
}

# ---------------------------------------------------------------------------
# Observability.exports (forge.TelemetryExport): extra places the env's
# telemetry is sent besides `destination`. Every collector forge renders for
# the env (the node agent on a cluster, the forwarder `forge env up` runs)
# gets one exporter per export, added to the pipelines that carry its signals.
# ---------------------------------------------------------------------------

_export_signal_on = lambda s: any, signal: str -> bool {
    (signal == "traces" and s.traces) or (signal == "metrics" and s.metrics) or (signal == "logs" and s.logs)
}

# The signals an export carries: the ones it names, else every signal its kind
# supports that the env ships. A NAMED signal the env switched off is refused
# by Observability's check, never dropped here.
_export_signals = lambda s: any, e: any -> [str] {
    list(e.signals) if e.signals else [x for x in _export_kind_signals(e.kind) if _export_signal_on(s, x)]
}

_exports_unshipped_msg = lambda exports: [any], s: any -> str {
    _bad = [x.name + " (" + ", ".join([y for y in x.signals if not _export_signal_on(s, y)]) + ")" for x in exports if len([y for y in x.signals if not _export_signal_on(s, y)]) > 0]
    "Observability.exports ${_bad} name a signal the env does not ship (Observability.signals): turn it on or drop it from the export"
}

_exports_empty_msg = lambda exports: [any], s: any -> str {
    "Observability.exports ${[x.name for x in exports if len(_export_signals(s, x)) == 0]} would carry no signal: every signal its kind supports is switched off in Observability.signals"
}

# Each export's credential must be supplied where the node agent reads it, or
# the DaemonSet never starts. Nothing to check without a cluster workload (no
# agent) or without exports.
_exports_supplied = lambda credential_sources: [any], o: any, required: [any], rendered: [any], delivered: [any] -> bool {
    _need = bool(o and o.enabled and o.exports and len(_cluster_targets(credential_sources)) > 0)
    (not _need) or all e in o.exports {
        (not e.credential) or any s in required { s.name == e.credential.name and s.namespace == o.agent.namespace and e.credential.key in s.keys } \
            or any s in rendered { s.name == e.credential.name and s.namespace == o.agent.namespace and e.credential.key in s.keys } \
            or any s in delivered { s.name == e.credential.name and _cps_ns(s) == o.agent.namespace and e.credential.key in CONTROL_PLANE_SECRET_KINDS[s.kind] }
    }
}

_exports_supplied_msg = lambda o: any -> str {
    _missing = [e for e in o.exports if e.credential] if o and o.exports else []
    ("Bundle.observability.exports credential(s) ${[e.name + ': ' + e.credential.name + ' (key ' + e.credential.key + ')' for e in _missing]} not all supplied for the node agent in namespace '${o.agent.namespace}', which reads each through a secretKeyRef (a missing one leaves the DaemonSet in CreateContainerConfigError). Declare it so the deploy can check it: `required_secrets = [forge.ExternalSecret {name = \"<secret>\", namespace = \"${o.agent.namespace}\", keys = [\"<key>\"]}]` for a Secret you provision out of band, or a `rendered_secrets` entry in that namespace for a local env") if _missing else ""
}

# Only exempt an env with exclusively hosted sources. Workloads includes
# implicit ML agents and explicit NodeAgents (_obs_workloads); databases,
# stores and independently declared telemetry can also need a collector.
# Hosted telemetry goes to the gateway and Shape.TelemetryExports instead.
_exports_all_hosted = lambda workloads: [any], infra: [any], frontends: [any], databases: [any], stores: [any], o: any, manifests: [any], stacks: [any] -> bool {
    len(workloads) + len(frontends) + len(databases) + len(stores) > 0 and len(infra) == 0 \
        and all w in workloads { w.runtime and w.runtime.type == "hosted" } \
        and all f in frontends { f.runtime and f.runtime.type == "hosted" } \
        and all d in databases { d.runtime and d.runtime.type == "hosted" } \
        and all s in stores { s.runtime.type == "hosted" } \
        and not o.telemetry and all g in manifests { not g.telemetry } \
        and len(_ml_telemetry(stacks, True, [])) == 0
}

# The projection of one export in `output.observability.exports`, as
# `forge env up` reads it for the local forwarder: signals resolved.
_render_export = lambda s: any, e: any -> any {
    {
        "name": e.name
        "kind": e.kind
        "signals": _export_signals(s, e)
        "endpoint": e.endpoint or None
        "protocol": (e.protocol or "http/protobuf") if e.kind == "otlp" else None
        "credential": {
            "name": e.credential.name
            "key": e.credential.key
        } if e.credential else None
        "org_slug": e.org_slug or None
        "url": e.url or None
        "auto_create_projects": e.auto_create_projects
        "site": e.site or None
    }
}

# The same export as the ObservabilityAgent record carries it (Go:
# pkg/deploy TelemetryExport).
_export_record = lambda s: any, e: any -> any {
    {
        "name": e.name
        "kind": e.kind
        "signals": _export_signals(s, e)
        "endpoint": e.endpoint or None
        "protocol": (e.protocol or "http/protobuf") if e.kind == "otlp" else None
        "credential": {
            "name": e.credential.name
            "key": e.credential.key
        } if e.credential else None
        "orgSlug": e.org_slug or None
        "url": e.url or None
        "autoCreateProjects": e.auto_create_projects
        "site": e.site or None
    }
}

# ---------------------------------------------------------------------------
# forge.ControlPlaneSecret: a Secret the declared control plane supplies and
# renews. The author's declarations plus the ones forge derives.
# ---------------------------------------------------------------------------

_cps_ns = lambda s: ControlPlaneSecret -> str {
    s.namespace or s.cluster.namespace
}

# One per cluster that runs the node agent when the destination is the control
# plane's ingest: that is the Secret the agent reads its token from.
_cps_derived = lambda derived_sources: [any], o: any -> [ControlPlaneSecret] {
    _on = bool(o and o.enabled and o.destination and o.destination.token_from_control_plane)
    _targets = {t.cluster: t for t in _cluster_targets(derived_sources)} if _on else {}
    [ControlPlaneSecret {
        name = OTEL_AGENT_TOKEN_SECRET
        cluster = t
        namespace = o.agent.namespace
        reason = "node agent OTLP credential (Observability.destination.token_from_control_plane)"
    } for _, t in _targets]
}

_cps_all = lambda credential_sources: [any], o: any, declared: [ControlPlaneSecret] -> [ControlPlaneSecret] {
    declared + _cps_derived(credential_sources, o)
}

_cps_key = lambda s: ControlPlaneSecret -> str {
    "${s.cluster.cluster}/${_cps_ns(s)}/${s.name}"
}

# The connected cluster a context is bound to, by any of the places an env
# names one (the same set the Go side merges: the secret's own cluster, the
# primary target, a workload's target, Bundle.connected_clusters). "" = none.
_cps_connected = lambda ctx: str, own: any, workloads: [any], cluster_target: any, connected_clusters: {str:str} -> str {
    _from_workloads = [w.runtime.target.connected_cluster for w in workloads if w.runtime and w.runtime.type == "cluster" and w.runtime.target.cluster == ctx and w.runtime.target.connected_cluster]
    (own.connected_cluster if own.connected_cluster else \
        (connected_clusters[ctx] if ctx in connected_clusters and connected_clusters[ctx] else \
            (cluster_target.connected_cluster if cluster_target and cluster_target.cluster == ctx and cluster_target.connected_cluster else \
                (_from_workloads[0] if len(_from_workloads) > 0 else ""))))
}

_cps_unbound = lambda workloads: [any], o: any, declared: [ControlPlaneSecret], cluster_target: any, connected_clusters: {str:str} -> [ControlPlaneSecret] {
    [s for s in _cps_all(workloads, o, declared) if not _cps_connected(s.cluster.cluster, s.cluster, workloads, cluster_target, connected_clusters)]
}

_cps_unbound_msg = lambda workloads: [any], o: any, declared: [ControlPlaneSecret], cluster_target: any, connected_clusters: {str:str} -> str {
    _bad = _cps_unbound(workloads, o, declared, cluster_target, connected_clusters)
    _ctxs = sorted({s.cluster.cluster: 0 for s in _bad})
    "Bundle.control_plane_secrets ${[s.name for s in _bad]} target cluster ${_ctxs}, which names no connected cluster. The control plane can only write a Secret into a cluster it holds a credential for, so there is nothing to deliver it with. Register the cluster once with `forge cloud cluster connect <name> --context ${_ctxs[0] if len(_ctxs) > 0 else '<context>'} --env ${option('env') or '<env>'}`, then name it on the target (`forge.ClusterTarget {connected_cluster = \"<name>\"}`) or at cluster level (`connected_clusters = {\"${_ctxs[0] if len(_ctxs) > 0 else '<context>'}\": \"<name>\"}` on the Bundle). A k3d cluster is not exempt: delivery needs the control plane to reach the cluster"
}

_cps_duplicates = lambda workloads: [any], o: any, declared: [ControlPlaneSecret] -> [str] {
    _all = _cps_all(workloads, o, declared)
    sorted({_cps_key(s): 0 for s in _all if len([x for x in _all if _cps_key(x) == _cps_key(s)]) > 1})
}

_cps_second_telemetry_token = lambda workloads: [any], o: any, declared: [ControlPlaneSecret] -> [str] {
    _all = [s for s in _cps_all(workloads, o, declared) if s.kind == "telemetry_token"]
    sorted({"${s.cluster.cluster}/${_cps_ns(s)}": 0 for s in _all if len([x for x in _all if x.cluster.cluster == s.cluster.cluster and _cps_ns(x) == _cps_ns(s) and x.name != s.name]) > 0})
}

# A control-plane Secret that something else ALSO provides. One Secret has one
# provider.
_cps_also_provided = lambda workloads: [any], o: any, declared: [ControlPlaneSecret], required: [any], rendered: [any], cluster_target: any -> [str] {
    sorted({_cps_key(s): 0 for s in _cps_all(workloads, o, declared) if \
        any r in required { r.name == s.name and r.namespace == _cps_ns(s) } \
        or any r in rendered { r.name == s.name and (r.namespace or (cluster_target.namespace if cluster_target else "")) == _cps_ns(s) }})
}

# The telemetry_token a cluster workload reads, if one is delivered to its
# cluster and namespace. Empty when none, or when the workload does not run on a
# cluster.
_cps_token_for = lambda w: any, rt: any, bundle: Bundle -> [ControlPlaneSecret] {
    [s for s in _cps_all(_obs_workloads(bundle.workloads, bundle.ml_stacks, bundle.observability), bundle.observability, bundle.control_plane_secrets) if rt.type == "cluster" and s.kind == "telemetry_token" and s.cluster.cluster == rt.target.cluster and _cps_ns(s) == rt.target.namespace]
}

# Whether forge wires the credential into w: it does unless the author set the
# headers themselves (an author's value always wins).
_cps_wires = lambda w: any, rt: any, bundle: Bundle -> bool {
    _env = w.env if w.env else {}
    _runs = rt.type == "cluster" and w.kind != "tool"
    _taken = len([v for v in (w.volumes if w.volumes else []) if v.name == CONTROL_PLANE_OTLP_VOLUME]) > 0
    _runs and len(_cps_token_for(w, rt, bundle)) > 0 and not _env_set(_env, "OTEL_EXPORTER_OTLP_HEADERS") and not _env_set(_env, "OTEL_EXPORTER_OTLP_HEADERS_FILE") and not _taken
}

# The optional Secret volume a wired workload mounts. Optional, so its pods
# start before the control plane has delivered the Secret; a whole-directory
# mount, so the kubelet refreshes the file when the Secret is rewritten.
_cps_volume = lambda w: any, rt: any, bundle: Bundle -> [tiers.Volume] {
    [tiers.Volume {
        name = CONTROL_PLANE_OTLP_VOLUME
        mountPath = CONTROL_PLANE_OTLP_DIR
        readOnly = True
        source = tiers.VolumeSource {secret = tiers.SecretVolumeSource {
            name = s.name
            optional = True
            items = [tiers.KeyToPath {key = CONTROL_PLANE_SECRET_KINDS["telemetry_token"][0], path = CONTROL_PLANE_OTLP_FILE}]
        }}
    } for s in _cps_token_for(w, rt, bundle)] if _cps_wires(w, rt, bundle) else []
}

# Host processes need a loopback port to export to — when this env can have a
# local collector at all. The collector (ClickStack, or the forwarder in front
# of a destination) is a compose service, so an env that runs no container
# (host processes and forge.HostInfra only) has none. There `dev_telemetry`
# decides alone: hosted ships to the org's store through a minted token, and
# local (by choice or by fallback) exports nothing — no endpoint is injected,
# so nothing retries a dead port; trace context still propagates. Only a
# destination, which names a forwarder such an env cannot run, still needs
# the port.
_env_runs_containers = lambda workloads: [any], frontends: [any] -> bool {
    any w in workloads { w.runtime and w.runtime.type == "compose" } or any f in frontends { f.runtime and f.runtime.type == "compose" }
}
_host_without_local_port = lambda workloads: [any], frontends: [any], o: any -> [str] {
    _needs = bool(o and o.enabled and o.local_port == 0) and (_env_runs_containers(workloads, frontends) or bool(o.destination))
    [w.name for w in workloads if w.runtime and w.runtime.type == "host" and w.kind != "tool"] if _needs else []
}
_host_without_local_port_msg = lambda workloads: [any], frontends: [any], o: any -> str {
    _names = _host_without_local_port(workloads, frontends, o)
    "${_names} run as host processes, which export OTLP to the local collector's loopback port: set Bundle.observability.local_port (the port the env's compose collector publishes)" if _env_runs_containers(workloads, frontends) else \
    "${_names} run as host processes in an env that runs no container, so it has no local collector, yet Bundle.observability declares a destination, which only a local forwarder (a compose service) sends to. Set Bundle.observability.local_port to a collector you run yourself, or drop the destination: with no destination and no local_port, a container-free env ships to the hosted store under dev_telemetry auto/hosted when signed in, and exports nothing otherwise"
}

# Table TTL for the local ClickStack: the longest retention hint, in hours.
# "" = the backend's default. ClickStack takes ONE TTL for all its tables.
observability_ttl = lambda o: Observability -> str {
    _days = max([o.retention.traces_days, o.retention.metrics_days, o.retention.logs_days])
    "${_days * 24}h" if _days > 0 else ""
}

# The FORGE_PROFILES value for a Profiling: the selected types in the
# runtime's order (forge/pkg/observe), or "none".
_profiling_types = lambda p: Profiling -> str {
    _on = [t[0] for t in [["cpu", p.cpu], ["heap", p.heap], ["alloc", p.alloc], ["goroutine", p.goroutine], ["mutex", p.mutex], ["block", p.block]] if t[1]]
    ",".join(_on) if _on else "none"
}

# A workload's `profiling` override, as the variables forge/pkg/observe reads.
# Nothing when it is unset (the runtime's defaults apply); each key only where
# the workload's own env leaves it unset, and the goroutine interval and the
# memory-pressure threshold only when the override names them.
_profiling_env = lambda w: any, env: {str:} -> {str:str} {
    _p = w.profiling if w.profiling else None
    ({FORGE_PROFILES = _profiling_types(_p)} if _p and not _env_set(env, "FORGE_PROFILES") else {}) \
        | ({FORGE_PROFILES_HEAP_INTERVAL = _p.heap_interval} if _p and not _env_set(env, "FORGE_PROFILES_HEAP_INTERVAL") else {}) \
        | ({FORGE_PROFILES_GOROUTINE_INTERVAL = _p.goroutine_interval} if _p and _p.goroutine_interval != Undefined and _p.goroutine_interval != None and not _env_set(env, "FORGE_PROFILES_GOROUTINE_INTERVAL") else {}) \
        | ({FORGE_PROFILES_MEMORY_PRESSURE = _profiling_memory_pressure(_p.memory_pressure_percent)} if _p and _p.memory_pressure_percent != Undefined and _p.memory_pressure_percent != None and not _env_set(env, "FORGE_PROFILES_MEMORY_PRESSURE") else {})
}

# The FORGE_PROFILES_MEMORY_PRESSURE value for a Profiling.memory_pressure_percent:
# "off" for 0, else the percentage ("80%").
_profiling_memory_pressure = lambda pct: int -> str {
    "off" if pct == 0 else "${pct}%"
}

# FORGE_OBSERVE_RESOURCE_METRICS for w: its own `resource_metrics`, else the
# env's ObservabilitySignals.resource_metrics, else nothing (the runtime's
# "auto"). Never over the workload's own env.
_resource_metrics_env = lambda w: any, b: Bundle, env: {str:} -> {str:str} {
    _env_mode = b.observability.signals.resource_metrics if b.observability and b.observability.signals else ""
    _mode = w.resource_metrics if w.resource_metrics else _env_mode
    {FORGE_OBSERVE_RESOURCE_METRICS = _mode} if _mode and not _env_set(env, "FORGE_OBSERVE_RESOURCE_METRICS") else {}
}

# A project-relative path the one way the PGO rules compare it: surrounding
# space trimmed, empty and `.` segments dropped ("./", "." and "" are the
# root; "./Dockerfile" is "Dockerfile"); an absolute path as it is.
# internal/cli pgoProjectPath is the same function. A GitSource (another
# repository's file) is no project path: "-", which matches nothing.
_pgo_project_path = lambda p: any -> str {
    _p = "-" if typeof(p) == "GitSource" else str(p).strip()
    _p if _p.startswith("/") else "/".join([s for s in _p.split("/") if s and s != "."])
}

# The image binary a command names, or "": the scaffolded Dockerfile's
# WORKDIR is /app, so /app/<bin>, /app/bin/<bin> and bin/<bin> all name
# <bin>. internal/cli commandBinary is the same function.
_pgo_command_binary = lambda c0: str -> str {
    _bin = c0[9:] if c0.startswith("/app/bin/") else (c0[5:] if c0.startswith("/app/") else (c0[4:] if c0.startswith("bin/") else ""))
    _bin if "/" not in _bin else ""
}

# The binary a DockerBuild workload runs, as the key its `pgo` names it by
# ("./cmd/<bin>"), or "". internal/cli dockerWorkloadBinary is the same
# rule, and the two must agree (kcl/tests/positive_build_pgo_docker_binary.k
# is rendered by both): a command naming an image binary is ./cmd/<bin>;
# with no command the project Dockerfile's ENTRYPOINT runs ./cmd/<project>;
# another Dockerfile runs a binary only when its pgo names it (the
# command's, or its only key).
_pgo_docker_binary = lambda w: any, b: DockerBuild, project: str -> str {
    _bin = _pgo_command_binary(w.command[0] if w.command else "")
    _from_cmd = "./cmd/${_bin}" if _bin else ""
    _project_df = _pgo_project_path(b.dockerfile) in ["", "Dockerfile"] and _pgo_project_path(b.context) == ""
    (_from_cmd if _from_cmd else ("" if w.command else ("./cmd/${project}" if project else ""))) if _project_df else \
        (_from_cmd if _from_cmd and _from_cmd in b.pgo else ([k for k in b.pgo][0] if len(b.pgo) == 1 else ""))
}

# Whether PGO is declared off for the binary w runs (kcl/schema.k PGO): by
# its build, else by the env's Bundle.pgo.
_pgo_off = lambda w: any, bundle: Bundle -> bool {
    _b = w.build if w.build else None
    _docker_bin = _pgo_docker_binary(w, _b, bundle.project) if _b and _b.type == "docker" else ""
    _env_off = bool(bundle.pgo) and bundle.pgo.enabled == False
    _declared_off = lambda p: any -> bool {
        p.enabled == False if typeof(p.enabled) == "bool" else _env_off
    }
    _declared_off(_b.pgo) if _b and _b.type == "go" else \
        ((_declared_off(_b.pgo[_docker_bin]) if _docker_bin in _b.pgo else _env_off) if _docker_bin else False)
}

# FORGE_PROFILES_PGO=off for a workload whose binary has PGO disabled: the
# runtime (forge/pkg/observe) then stops attaching the per-frame start lines
# `forge pgo pull` reads, which nothing would use. Unless the workload's own
# env sets it.
_pgo_env = lambda w: any, bundle: Bundle, env: {str:} -> {str:str} {
    {FORGE_PROFILES_PGO = "off"} if not _env_set(env, "FORGE_PROFILES_PGO") and _pgo_off(w, bundle) else {}
}

# The release handshake's service half (forge/pkg/serverkit
# ReleaseConfigFromEnv, which serverkit.NewChain's default Release slot
# reads). Each key is derived only when its source is known and the author
# left it unset:
#
#   FORGE_RELEASE                 Bundle.release: the release this render
#                                 ships, stamped on every response as
#                                 x-forge-release.
#   FORGE_RELEASE_SEQ             that release's sequence, from the
#                                 `release_seqs` option.
#   FORGE_MIN_CLIENT_RELEASE      Workload.skew.min_client_release, the floor.
#   FORGE_MIN_CLIENT_RELEASE_SEQ  the floor's sequence, from `release_seqs`.
#                                 Without it the floor is named but NOT
#                                 enforced: release ids are not orderable,
#                                 and serverkit refuses a caller only on
#                                 sequences.
#
# `release_seqs` is a JSON object, release id -> sequence (a larger sequence
# is a newer release), bound by forge (kclrender.WithReleaseSeqs) from the
# env's release ledger for the release a deploy ships and every floor its
# workloads declare: a release's sequence is its cut time in Unix
# milliseconds (internal/cli/release_seqs.go).
_release_seqs = lambda -> {str:} {
    _raw = option("release_seqs") or ""
    json.decode(_raw) if _raw else {}
}

_release_env = lambda w: any, bundle: Bundle, env: {str:} -> {str:str} {
    _seqs = _release_seqs()
    # An author-supplied ID (including a secret reference) must not inherit
    # the declared ID's sequence. Authors can supply its matching sequence.
    _rel = bundle.release if not _env_set(env, "FORGE_RELEASE") else ""
    _floor = w.skew.min_client_release if w.skew and w.skew.min_client_release and not _env_set(env, "FORGE_MIN_CLIENT_RELEASE") else ""
    ({FORGE_RELEASE = _rel} if _rel and not _env_set(env, "FORGE_RELEASE") else {}) \
        | ({FORGE_RELEASE_SEQ = str(_seqs[_rel])} if _rel and _rel in _seqs and not _env_set(env, "FORGE_RELEASE_SEQ") else {}) \
        | ({FORGE_MIN_CLIENT_RELEASE = _floor} if _floor and not _env_set(env, "FORGE_MIN_CLIENT_RELEASE") else {}) \
        | ({FORGE_MIN_CLIENT_RELEASE_SEQ = str(_seqs[_floor])} if _floor and _floor in _seqs and not _env_set(env, "FORGE_MIN_CLIENT_RELEASE_SEQ") else {})
}

# --- native sign-in: what the broker's handoff allowlist is derived from -----
#
# A ClientApp that signs in (`sign_in = True`, and only that: not its
# placement, platform or any other field) hands the broker its redirect: the
# private-use scheme named for its app id, `<scheme>:<redirect_path>`, and its
# universal link when it claims one. An app id that is no reverse-domain name
# has no valid scheme and contributes nothing (it can still report telemetry).
_CLIENT_APP_REDIRECT_DEFAULT_PATH: str = "/auth/handoff/callback"

# The URL scheme of an app id: lower case, '_' written '-' (a scheme allows
# neither upper case in the allowlist nor an underscore).
_client_app_scheme = lambda a: any -> str {
    regex.replace(a.app_id.lower(), "_", "-")
}

# The env's apps that sign in: the one predicate every sign-in derivation
# (the handoff allowlist, the built-in pages, a hosted identity's apps) reads.
_signing_client_apps = lambda b: Bundle -> [ClientApp] {
    [a for a in _all_client_apps(b) if a.sign_in]
}

_handoff_scheme_redirects = lambda b: Bundle -> [str] {
    _apps = [a for a in _signing_client_apps(b) if "." in a.app_id]
    sorted({"${_client_app_scheme(a)}:${a.redirect_path or _CLIENT_APP_REDIRECT_DEFAULT_PATH}": 0 for a in _apps})
}

_handoff_universal_links = lambda b: Bundle -> [str] {
    sorted({a.universal_link: 0 for a in _signing_client_apps(b) if a.universal_link})
}

# Whether the env serves a web sign-in page of its own. Without one, a native
# app's system browser has nowhere to sign in, so the broker serves its
# minimal built-in pages.
_has_web_frontend = lambda b: Bundle -> bool {
    len([f for f in b.frontends if f.type in ["nextjs", "vite"]]) > 0
}

# Whether w runs the sign-in broker of an identity: it is the workload of a
# native_broker application.
_runs_native_broker = lambda w: any, b: Bundle -> bool {
    len([a for id in _idns(b) for a in _idn_apps(b.workloads, id, b.env, b.project) if a.kind == "native_broker" and a.workload == w.name]) > 0
}

# The handoff config forge derives for the broker workload w from the env's
# ClientApps, each only where the author left it unset.
_handoff_env = lambda w: any, bundle: Bundle, env: {str:} -> {str:str} {
    _sch = _handoff_scheme_redirects(bundle)
    _links = _handoff_universal_links(bundle)
    ({HANDOFF_REDIRECTS = ",".join(_sch)} if _sch and not _env_set(env, "HANDOFF_REDIRECTS") else {}) \
        | ({HANDOFF_NATIVE_REDIRECTS = ",".join(_links)} if _links and not _env_set(env, "HANDOFF_NATIVE_REDIRECTS") else {}) \
        | ({BUILTIN_AUTH_PAGES = "true"} if (_sch or _links) and not _has_web_frontend(bundle) and not _env_set(env, "BUILTIN_AUTH_PAGES") else {})
}

# The keys forge derives for w on rt (only those the author left unset).
_derived_env = lambda w: any, rt: any, bundle: Bundle -> {str:} {
    _env = w.env if w.env else {}
    _runs = rt.type in _RUNS_A_PROCESS and w.kind != "tool"
    _gml = _gomemlimit(w, rt) if _runs else ""
    # A Telemetry's service_name is the workload's service.name, and a
    # platform-scoped one carries no env identity (kcl/telemetry.k).
    _platform = bool(w.telemetry and w.telemetry.scope == "platform")
    _tel = _tel_env(w, rt, bundle, _env) if _runs and w.telemetry else {}
    # A resolved Telemetry entry occupies a default slot just like explicit
    # env. Let _obs_env see it first so transport and sampler pairs stay
    # together, rather than unioning two incompatible scalar values.
    _set = {k: v for k, v in _env if k not in _tel} | _tel
    ({OTEL_SERVICE_NAME = _tel_service_name(w)} if _runs and not _env_set(_set, "OTEL_SERVICE_NAME") else {}) \
        | ({OTEL_RESOURCE_ATTRIBUTES = _otel_resource_attributes(bundle)} if _runs and not _platform and not _env_set(_set, "OTEL_RESOURCE_ATTRIBUTES") else {}) \
        | (_obs_env(rt, bundle, _set) if _runs else {}) \
        | _tel \
        | (_profiling_env(w, _env) if _runs else {}) \
        | (_resource_metrics_env(w, bundle, _env) if _runs else {}) \
        | (_pgo_env(w, bundle, _env) if _runs else {}) \
        | (_release_env(w, bundle, _env) if _runs else {}) \
        | (_handoff_env(w, bundle, _env) if _runs and _runs_native_broker(w, bundle) else {}) \
        | ({OTEL_EXPORTER_OTLP_HEADERS_FILE = CONTROL_PLANE_OTLP_DIR + "/" + CONTROL_PLANE_OTLP_FILE} if _cps_wires(w, rt, bundle) else {}) \
        | _admin_env(w, rt, bundle, _env) \
        | ({GOMEMLIMIT = _gml} if _gml else {})
}

# ---------------------------------------------------------------------------
# forge.AdminActions: the internal admin listener's port, env and keys.
#
# An env that enables admin actions (Bundle.admin_actions) gives each
# forge-built service on a cluster or hosted runtime WHOSE PROCESS SERVES AN
# ADMIN ACTION (_admin_serves_action) what its generated admin listener
# (forge/pkg/serverkit NewAdminListener) reads:
#
#   port   ADMIN_PORT_NAME at AdminActions.port (h2c), never exposed, never
#          given a domain; pkg/deploy's NetworkPolicy admits it only from the
#          control plane's executor range
#   env    FORGE_ADMIN_ADDR, FORGE_ADMIN_IMPERSONATION when the env opts in,
#          and the operator keys with the issuer and audience: files under
#          ADMIN_DIR on a cluster (the admin_jwks Secret, re-read when the
#          control plane re-delivers it), managed secrets on hosted
#   keys   one admin_jwks ControlPlaneSecret per cluster namespace that runs
#          one (_admin_cps), which the control plane delivers. With
#          AdminActions.keys_object = "config_map" the object delivered and
#          mounted is a ConfigMap of the same name
#
# All three are optional to the pod: it starts before the first delivery, and
# the admin listener answers Unavailable until the keys arrive. A disabled
# env renders none of it, and the app then starts no admin listener.
# ---------------------------------------------------------------------------

_admin_on = lambda bundle: Bundle -> bool {
    bool(bundle.admin_actions and bundle.admin_actions.enabled)
}

# Whether w runs an admin listener on rt: a forge-built service on a runtime
# the control plane reaches (a cluster through a port-forward, hosted through
# its executor) whose process serves at least one admin action.
_admin_serves = lambda w: any, rt: any, bundle: Bundle -> bool {
    _admin_runs(bundle.admin_actions, w, rt)
}
_admin_runs = lambda a: any, w: any, rt: any -> bool {
    bool(a and a.enabled) and w.kind == "service" and bool(w.build) and bool(rt) and rt.type in ["cluster", "hosted"] and _admin_serves_action(w)
}

# Which processes serve the project's admin actions: `-D forge_admin_serves`,
# {"binary": <the module's binary>, "commands": [<command path>, ...]}, the
# command paths of the processes (//forge:root) whose route sets serve a
# service declaring an action. forge binds it on every render it drives,
# from gen/forge_admin_actions/ and gen/forge_service_catalog.json
# (internal/adminserve), for the reason frontend_outputs is an option: it is
# a fact of the project's CODE, the same in every env. Unbound — a plain
# `kcl run`, or a project that declares no action — no workload serves one.
_admin_serving = lambda -> {str:} {
    _raw = option("forge_admin_serves") or ""
    json.decode(_raw) if _raw else {}
}

# The executable w runs: its command's, else its GoBuild's package name, else
# "" (forge cannot tell). internal/adminserve Workload.Binary is the same rule.
_admin_base = lambda p: str -> str {
    _t = p.rstrip("/")
    _t.split("/")[-1] if _t else ""
}
_admin_binary = lambda w: any -> str {
    _admin_base(w.command[0]) if w.command else (_admin_base(w.build.cmd) if w.build and w.build.type == "go" and w.build.cmd else "")
}

# Whether w's process serves an admin action: it runs the module's binary
# with the command path of a process that does as its args.
# internal/adminserve Project.Serves is the same rule, and the release shape
# names each action's workload by it.
_admin_serves_action = lambda w: any -> bool {
    _s = _admin_serving()
    _bin = _admin_binary(w)
    bool(_s) and bool(_bin) and _bin == _s.binary and (w.args or []) in (_s.commands or [])
}

# The admin_jwks Secrets the control plane delivers: one per cluster
# namespace that runs an admin listener (a hosted workload reads managed
# secrets the control plane writes from the shape's admin_actions instead).
_admin_cps = lambda workloads: [any], a: any -> [ControlPlaneSecret] {
    _targets = {"${w.runtime.target.cluster}/${w.runtime.target.namespace}": w.runtime.target for w in workloads if _admin_runs(a, w, w.runtime) and w.runtime.type == "cluster"}
    [ControlPlaneSecret {
        name = ADMIN_JWKS_SECRET_NAME
        cluster = t
        kind = ADMIN_JWKS_SECRET_KIND
        object = a.keys_object
        keys = CONTROL_PLANE_SECRET_KINDS[ADMIN_JWKS_SECRET_KIND]
        reason = "admin actions: the env's operator-token signing keys, issuer and audience"
    } for _, t in _targets]
}

# The admin port, after refusing a declared port that would collide with it.
_admin_ports = lambda w: any, rt: any, bundle: Bundle -> [tiers.Port] {
    _port = bundle.admin_actions.port if _admin_on(bundle) else 0
    _clash = [p.name for p in (w.ports or []) if p.name == ADMIN_PORT_NAME or p.port == _port] if _admin_on(bundle) else []
    assert len(_clash) == 0, \
        "workload '${w.name}' declares port ${_clash}, but admin port ${ADMIN_PORT_NAME} (${_port}) is internal: it can never be routed, so no declared port may take its name or number. Rename or renumber the port, or move the admin listener with Bundle.admin_actions.port"
    [tiers.Port {name = ADMIN_PORT_NAME, port = _port, appProtocol = "h2c"}] if _admin_serves(w, rt, bundle) else []
}

# The admin listener's env, for the keys the author left unset.
_admin_env = lambda w: any, rt: any, bundle: Bundle, env: {str:} -> {str:} {
    _serves = _admin_serves(w, rt, bundle)
    _a = bundle.admin_actions
    _base: {str:} = {FORGE_ADMIN_ADDR = ":${_a.port}"} if _serves else {}
    _imp: {str:} = {FORGE_ADMIN_IMPERSONATION = "true"} if _serves and _a.impersonation else {}
    _files: {str:} = {
        FORGE_ADMIN_JWKS_FILE = ADMIN_DIR + "/jwks.json"
        FORGE_ADMIN_ISSUER_FILE = ADMIN_DIR + "/issuer"
        FORGE_ADMIN_AUDIENCE_FILE = ADMIN_DIR + "/audience"
    } if _serves and rt.type == "cluster" else {}
    _managed: {str:} = {
        FORGE_ADMIN_JWKS = _TManagedIdSecret {name = ADMIN_JWKS_MANAGED_SECRET, optional = True}
        FORGE_ADMIN_ISSUER = _TManagedIdSecret {name = ADMIN_ISSUER_MANAGED_SECRET, optional = True}
        FORGE_ADMIN_AUDIENCE = _TManagedIdSecret {name = ADMIN_AUDIENCE_MANAGED_SECRET, optional = True}
    } if _serves and rt.type == "hosted" else {}
    {k: v for d in [_base, _imp, _files, _managed] for k, v in d if not _env_set(env, k)}
}

# The admin_jwks object a cluster workload mounts at ADMIN_DIR: optional, so
# the pod starts before the control plane's first delivery.
_admin_volumes = lambda w: any, rt: any, bundle: Bundle -> [tiers.Volume] {
    [tiers.Volume {
        name = ADMIN_PORT_NAME
        mountPath = ADMIN_DIR
        readOnly = True
        source = _admin_keys_source(bundle.admin_actions.keys_object)
    }] if _admin_serves(w, rt, bundle) and rt.type == "cluster" else []
}

_admin_keys_source = lambda object: str -> tiers.VolumeSource {
    _items = [tiers.KeyToPath {key = k, path = k} for k in CONTROL_PLANE_SECRET_KINDS[ADMIN_JWKS_SECRET_KIND]]
    tiers.VolumeSource {configMap = tiers.ConfigMapVolumeSource {name = ADMIN_JWKS_SECRET_NAME, optional = True, items = _items}} if object == "config_map" else tiers.VolumeSource {secret = tiers.SecretVolumeSource {name = ADMIN_JWKS_SECRET_NAME, optional = True, items = _items}}
}

# The env w runs with on rt: its own, then the derived defaults. A blank
# author value keeps its position and takes the derived value.
_effective_env = lambda w: any, rt: any, bundle: Bundle -> {str:} {
    _gone = _idn_shadowed(w, rt, bundle)
    _own = {k: v for k, v in (w.env if w.env else {}) if k not in _gone} if _gone else (w.env if w.env else {})
    _idn = _idn_env(w, rt, bundle)
    # The identity's entries replace whatever the author left in the same
    # slot, in place. `|` refuses two values of different types, and a blank
    # or defaulted literal legitimately gives way to a reference, so the
    # identity layer is laid over by comprehension; everything else keeps
    # `|` and its rule that a blank author value keeps its position and takes
    # the derived value.
    _base = {k: (_idn[k] if k in _idn else v) for k, v in _own} if _idn else _own
    _rest = {k: v for k, v in _idn if k not in _own} if _idn else {}
    (_base | _derived_env(w, rt, bundle)) | _rest
}

# ---------------------------------------------------------------------------
# forge.ManagedIdentity: resolution, derivation and lowering.
#
# The declaration is small on purpose. Everything else is DERIVED here, from
# the env's own workloads, so nothing is copy-pasted and no app code changes:
#
#   applications  one native_broker `<env>:<workload>` for the workload named
#                 `api`, else one per service workload
#   consumers     every service workload on a runtime that can reach the
#                 instance (hosted identity: cluster, hosted; host-run
#                 identity: host, cluster)
#   deliveries    ControlPlaneSecrets of kind identity / identity_jwks /
#                 identity_machine_key, one set per cluster namespace that
#                 runs a consumer
#   config        each consumer's typed config fields, as env values:
#                   hosted referrer   a reserved managed secret
#                   cluster referrer  a key of the delivered Secret (a FILE,
#                                     re-read on change, for the broker token
#                                     and the JWKS snapshot)
#                   host-run identity the env's secret store, by env var name
# ---------------------------------------------------------------------------

_idn_rt = lambda id: any -> str {
    id.runtime.type if id.runtime else "hosted"
}

# Every identity the Bundle declares, in declaration order. `identity` is
# sugar for `identities = [identity]`, so everything below reads this list and
# never Bundle.identity: one identity renders the same whichever way it is
# spelled.
_idn_all = lambda identity: any, identities: [any] -> [any] {
    [identity] if identity else (identities if identities else [])
}
_idns = lambda b: Bundle -> [any] {
    _idn_all(b.identity, b.identities)
}

# How a message names an identity: "Bundle.identity" while the env declares
# one, so every message a single identity gets reads as it always did.
_idn_label = lambda ids: [any], id: any -> str {
    "Bundle.identity" if len(ids) <= 1 else "Bundle.identities[${id.name}]"
}

# The runtimes a consumer may run on, given where the instance runs.
_idn_reach = lambda id: any -> [str] {
    ["host", "cluster"] if _idn_rt(id) == "host" else ["cluster", "hosted"]
}

_idn_tok = lambda s: str -> str {
    regex.replace(s.upper(), r"[^A-Z0-9]+", "_")
}

_idn_secret = lambda id: any -> str {
    IDENTITY_SECRET_PREFIX + id.name
}

_idn_services = lambda workloads: [any], id: any -> [any] {
    [w for w in workloads if w.kind == "service" and w.runtime and w.runtime.type in _idn_reach(id)]
}

_idn_apps = lambda workloads: [any], id: any, env: str, project: str -> [IdentityApplication] {
    _svc = _idn_services(workloads, id)
    _api = [w for w in _svc if w.name == "api"]
    id.applications if id.applications else [IdentityApplication {
        name = "${env or project}:${w.name}"
        workload = w.name
        kind = "native_broker"
    } for w in (_api if _api else _svc)]
}

_idn_app_of = lambda apps: [any], workload: str -> str {
    _m = [a.name for a in apps if a.workload == workload]
    _m[0] if _m else ""
}

_idn_consumers = lambda workloads: [any], id: any, env: str, project: str -> [IdentityConsumer] {
    _apps = _idn_apps(workloads, id, env, project)
    _base = id.consumers if id.consumers else [IdentityConsumer {workload = w.name} for w in _idn_services(workloads, id)]
    [IdentityConsumer {
        workload = c.workload
        application = c.application or _idn_app_of(_apps, c.workload)
        if c.fields:
            fields = c.fields
        deliver_only = c.deliver_only
        omit = c.omit
    } for c in _base]
}

_idn_workload = lambda workloads: [any], name: str -> any {
    _m = [w for w in workloads if w.name == name]
    _m[0] if _m else Undefined
}

# Names a declaration points at that the env cannot honour. Empty = fine.
_idn_bad_apps = lambda workloads: [any], id: any, env: str, project: str -> [str] {
    [a.workload for a in _idn_apps(workloads, id, env, project) if len([w for w in workloads if w.name == a.workload and w.kind == "service"]) == 0] if id else []
}
_idn_bad_consumers = lambda workloads: [any], id: any, env: str, project: str -> [str] {
    [c.workload for c in _idn_consumers(workloads, id, env, project) if len([w for w in _idn_services(workloads, id) if w.name == c.workload]) == 0] if id else []
}

# The keys an application contributes to the delivered Secret.
_idn_app_keys = lambda a: any -> [str] {
    _t = _idn_tok(a.name)
    ["${_t}_CLIENT_ID", "${_t}_REDIRECT_URI"] + (["${_t}_BROKER_TOKEN", "${_t}_LOGIN_URI"] if a.kind == "native_broker" else [])
}

# Whether the declaration takes over the instance's login policy: methods,
# signup or social away from their defaults. Otherwise the control plane
# leaves the policy alone and delivers no `login_policy`, and the broker keeps
# its legacy behaviour. pkg/release.ShapeIdentity.DeclaresLoginPolicy is the
# same predicate over the shape.
# The minutes a ManagedIdentity.code_lifetime ("30m", "24h", "7d") names
# (schema.k checks it with its own copy: a `_` name is private to its file).
_idn_code_lifetime_minutes = lambda s: str -> int {
    int(s[:-1]) * (1 if s[-1] == "m" else (60 if s[-1] == "h" else 1440))
}

_idn_declares_login_policy = lambda id: any -> bool {
    True if id and (id.methods != ["password"] or _idn_declares_signup(id) or len(id.social) > 0) else False
}
_idn_declares_signup = lambda id: any -> bool {
    True if id.signup != "invite" or id.signup_role else False
}

# The outputs one consumer is handed. `login_policy` is the native broker's,
# and only when the declaration takes over the login policy: a v1
# declaration renders exactly as it did.
_idn_outputs = lambda c: any, apps: [any], id: any -> [str] {
    _app = [a for a in apps if a.name == c.application]
    _inst = ["audience", "issuer", "jwks", "roles_claim", "scopes"]
    _web = ["client_id", "redirect_uri"]
    _native = ["broker_token", "idp_base", "login_uri"] + (["login_policy"] if _idn_declares_login_policy(id) else [])
    [o for o in _inst + (_web + (_native if _app[0].kind == "native_broker" else []) if _app else []) if o not in c.omit]
}

# --- v2: mail, and the social secrets no workload reads ----------------------

# The mailpit HostInfra a host-run identity's mail goes to: the one
# IdentityOnHost.mail names, else the env's only mailpit. "" = none.
_idn_dev_mail = lambda id: any, infra: [any] -> str {
    _mp = [i.name for i in infra if i.engine == "mailpit"]
    _named = id.runtime.mail if id and id.runtime and id.runtime.type == "host" else ""
    "" if not id or _idn_rt(id) != "host" else (_named if _named in _mp else ("" if _named else (_mp[0] if len(_mp) == 1 else "")))
}

# "Mail available" (M): BYO smtp; a hosted instance whose email delivery is not
# "none" (platform delivery is the default); a host-run one with a mailpit; or
# an email.sender (whose own rules, _idn_sender_errors, make it deliverable).
_idn_mail_available = lambda id: any, infra: [any] -> bool {
    True if id.smtp or (_idn_rt(id) == "hosted" and (not id.email or id.email.delivery != "none")) or _idn_dev_mail(id, infra) or (id.email and id.email.sender) else False
}

# --- email.sender: the forge.Email an identity's mail is sent as ------------

# The forge.Email an identity's email.sender names, or None (no sender, or a
# name the env does not declare, which _idn_sender_errors refuses).
_idn_sender = lambda id: any, emails: [any] -> any {
    _es = [e for e in emails if id.email and id.email.sender and e.name == id.email.sender]
    _es[0] if _es else None
}

# Where a sender is delivered: _email_rt, or "" without one.
_idn_sender_rt = lambda id: any, emails: [any] -> str {
    _s = _idn_sender(id, emails)
    _email_rt(_s) if _s else ""
}

# The sender's From parts, the identity's own value winning: the local part
# (the identity's when it leaves the default), the display name and reply-to.
_idn_sender_local = lambda id: any, s: any -> str {
    id.email.from_local if id.email.from_local != "no-reply" or not s else s.from_local
}
_idn_sender_from_name = lambda id: any, s: any -> str {
    id.email.from_name if id.email.from_name or not s else s.from_name
}
_idn_sender_reply_to = lambda id: any, s: any -> str {
    id.email.reply_to if id.email.reply_to or not s else s.reply_to
}

# The mailpit HostInfra a host-run identity's mail goes to: its sender's
# Mailpit when the sender is on one, else _idn_dev_mail's.
_idn_dev_mail_of = lambda id: any, emails: [any], infra: [any] -> str {
    _s = _idn_sender(id, emails)
    _mp = _email_mailpits(_s, infra) if _s and _email_rt(_s) == "mailpit" and _idn_rt(id) == "host" else []
    _mp[0].name if _mp else _idn_dev_mail(id, infra)
}

# Every identity's email.sender rule, as messages (empty = fine). A sender
# names an Email of the Bundle, and is delivered where the instance can send
# through it: a hosted Email from a hosted instance (the platform relay); an
# SMTP server from either, lowered to the `smtp` block the control plane and
# the dev IdP already read, so its password is a forge.ManagedSecret and its
# username a literal, and never in plaintext from a hosted instance; the
# env's Mailpit from a host-run one.
_idn_sender_errors = lambda ids: [any], emails: [any], infra: [any] -> [str] {
    [e for id in ids for e in _idn_sender_errors_of(_idn_label(ids, id), id, emails, infra)]
}
_idn_sender_errors_of = lambda l: str, id: any, emails: [any], infra: [any] -> [str] {
    _name = id.email.sender if id.email else ""
    _s = _idn_sender(id, emails)
    _rt = _email_rt(_s) if _s else ""
    _smtp = _s.runtime if _rt == "smtp" else None
    _mailpits = [i.name for i in _email_mailpits(_s, infra)] if _rt == "mailpit" else []
    [str(r[1]) for r in [
        [True if not _name or _s else False, \
            "${l}.email.sender names email '${_name}', which this environment does not declare. Declared emails: ${[e.name for e in emails]}. Declare it in Bundle.emails (forge.Email)"]
        [True if _rt != "hosted" or _idn_rt(id) == "hosted" else False, \
            "${l}.email.sender '${_name}' is on forge.OnHosted, which delivers a hosted instance's mail, and this identity runs on forge.IdentityOnHost. Bind the Email to forge.EmailOnMailpit (or forge.EmailOnSMTP) in this env"]
        [True if _rt != "mailpit" or _idn_rt(id) == "host" else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnMailpit, the env's Mailpit on this machine, which a hosted instance cannot reach. Bind the Email to forge.OnHosted {} or forge.EmailOnSMTP in this env"]
        [True if _rt != "mailpit" or _idn_rt(id) != "host" or not id.runtime.mail or id.runtime.mail in _mailpits else False, \
            "${l}.runtime = IdentityOnHost names mail '${id.runtime.mail if _idn_rt(id) == 'host' else ''}', but its email.sender '${_name}' is on a different Mailpit: name one (drop IdentityOnHost.mail, or point the Email's EmailOnMailpit.infra at it)"]
        [True if _rt != "smtp" or _s.domain else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnSMTP and names no domain, so the identity's mail has no From address. Set domain = \"mail.example.com\" on the Email"]
        [True if not _smtp or typeof(_smtp.password) == "ManagedSecret" else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnSMTP, whose password the identity reads from the env's secret store, so it must be a forge.ManagedSecret {name = ...}${' (it is a forge.SecretRef)' if _smtp and _smtp.password else ' (it declares none, and the relay must authenticate)'}"]
        [True if not _smtp or typeof(_smtp.username) == "str" else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnSMTP with a username that is a secret reference, and an identity's SMTP username is a literal (only its password is read from the env's secret store). Declare username as a literal, or keep the identity on its own `smtp`"]
        [True if not _smtp or _smtp.tls == "none" else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnSMTP with tls = \"${_smtp.tls if _smtp else ''}\", which the identity SMTP shape cannot represent. TLS modes starttls and implicit are not supported for identity email.sender; use forge.OnHosted for hosted identity mail, or forge.EmailOnMailpit for local mail"]
        [True if not _smtp or _smtp.tls != "none" or _idn_rt(id) == "host" else False, \
            "${l}.email.sender '${_name}' is on forge.EmailOnSMTP with tls = \"none\", a server on this machine that a hosted instance cannot reach. Use a TLS submission server"]
    ] if not r[0]]
}
_idn_no_mail_msg = lambda id: any -> str {
    ("declare smtp, or a forge.HostInfra with engine 'mailpit' (named by IdentityOnHost.mail when the env has several)" if _idn_rt(id) == "host" else "declare smtp, or drop email.delivery = \"none\" to use platform delivery") if id else ""
}

# A social provider's secret: an OAuth client secret, or Apple's private key.
_idn_social_secret = lambda s: any -> any {
    s.private_key if s.type == "apple" else s.client_secret
}

# Whether a provider hands its tokens on. Apple's has no pass_tokens: its
# tokens open no API worth calling.
_idn_passes_tokens = lambda s: any -> bool {
    True if s.type != "apple" and s.pass_tokens else False
}

# The workloads whose env reads a social client secret by its store name.
_idn_social_secret_readers = lambda workloads: [any], id: any -> [str] {
    _names = [_idn_social_secret(s).name for s in id.social] if id else []
    [w.name for w in workloads if _names and w.env and any _, v in w.env { (typeof(v) == "ManagedSecret" and v.name in _names) or (typeof(v) == "SecretRef" and v.store_key and v.store_key in _names) }]
}

# --- a hosted identity's inputs ---------------------------------------------
#
# The managed secrets a HOSTED identity READS (each social provider's client
# secret, and its client id when that is a secret; the smtp password, its own
# or an email.sender's on forge.EmailOnSMTP) are read by the control plane's
# identity reconciler, which on Reliant Cloud may read only names under
# IDENTITY_MANAGED_PREFIX: any other name is a denied read. They belong under
# IDENTITY_INPUT_PREFIX, the part of RELIANT_IDENTITY_* no well-named identity
# writes its outputs to. A name elsewhere under RELIANT_IDENTITY_ is read
# today and still accepted, with a warning
# (pkg/release.IdentityInputWarnings). A control plane the author runs
# (ControlPlane.endpoint names another one) sets its own secret policy, which
# the render cannot know, so there every name renders, with that warning. A
# host-run identity reads the env's own store, so it takes any name.

# [[field, name]] of every managed secret id reads as an input.
_idn_inputs = lambda id: any, emails: [any] -> [[str]] {
    _snd = _idn_sender(id, emails)
    _pw = _snd.runtime.password if _snd and _email_rt(_snd) == "smtp" else None
    [["social[${s.type}].client_id", s.client_id.name] for s in id.social if typeof(s.client_id) != "str"] \
    + [["social[${s.type}]." + ("private_key" if s.type == "apple" else "client_secret"), _idn_social_secret(s).name] for s in id.social] \
    + ([["smtp.password", id.smtp.password.name]] if id.smtp else []) \
    + ([["email.sender '${_snd.name}' password", _pw.name]] if _pw and typeof(_pw) == "ManagedSecret" else [])
}

# The reserved name of a hosted identity input now named n: n under
# IDENTITY_INPUT_PREFIX, else that prefix before n with any
# IDENTITY_MANAGED_PREFIX dropped (pkg/release.IdentityInputSecretName).
_idn_input_name = lambda n: str -> str {
    n if n.startswith(IDENTITY_INPUT_PREFIX) else IDENTITY_INPUT_PREFIX + (n[len(IDENTITY_MANAGED_PREFIX):] if n.startswith(IDENTITY_MANAGED_PREFIX) else n)
}

# Every hosted identity input rule, as messages (empty = fine). Judged only
# for an env on Reliant Cloud, whose secret policy forge knows; elsewhere the
# same names are warnings, so a declaration that works on a self-run control
# plane keeps rendering.
#
#   readable  an input is named under IDENTITY_MANAGED_PREFIX, the only names
#             the reconciler may read
#   apart     an input under IDENTITY_INPUT_PREFIX is not inside a hosted
#             identity's own output names, RELIANT_IDENTITY_<token>_*: an
#             identity named `input` or `input-...` writes there, and the
#             control plane deletes everything under it when that identity
#             is removed, the author's client secret included. The name
#             alone is legal; only the two together in one env are refused.
_idn_input_errors = lambda ids: [any], emails: [any], reliant_cloud: bool -> [str] {
    _hosted = [i for i in ids if _idn_rt(i) == "hosted"] if reliant_cloud else []
    _ins = [["${_idn_label(ids, i)}.${x[0]}", x[1]] for i in _hosted for x in _idn_inputs(i, emails)]
    _outs = [[IDENTITY_MANAGED_PREFIX + _idn_tok(i.name) + "_", i.name] for i in _hosted]
    ["${x[0]} is the managed secret '${x[1]}', which Reliant Cloud cannot read: it reads a hosted identity's inputs only under ${IDENTITY_MANAGED_PREFIX}. Name it ${_idn_input_name(x[1])}: store the value with `forge secret set --env <env> ${_idn_input_name(x[1])}` and declare forge.ManagedSecret {name = \"${_idn_input_name(x[1])}\"}" for x in _ins if not x[1].startswith(IDENTITY_MANAGED_PREFIX)] \
    + ["${x[0]} is the managed secret '${x[1]}', inside the names identity '${o[1]}' writes its outputs under (${o[0]}*): the control plane deletes all of them when that identity is removed, this input included. Rename identity '${o[1]}' (its name is its output prefix), or name the input outside ${o[0]}" for x in _ins if x[1].startswith(IDENTITY_INPUT_PREFIX) for o in _outs if x[1].startswith(o[0])]
}

# --- the Bundle's rules over its identities ---------------------------------

# The Bundle-level rules of one identity, as the messages of those it breaks
# (empty = fine), in the order they were always judged. l names the identity
# in each message (_idn_label).
_idn_bundle_errors_of = lambda l: str, id: any, workloads: [any], infra: [any], env: str, project: str, lifecycle: any, control_plane: any -> [str] {
    _host = True if id.runtime and id.runtime.type == "host" else False
    _bad_apps = _idn_bad_apps(workloads, id, env, project)
    _bad_consumers = _idn_bad_consumers(workloads, id, env, project)
    _readers = _idn_social_secret_readers(workloads, id)
    [str(r[1]) for r in [
        [True if _idn_rt(id) != "hosted" or control_plane else False, \
            "${l} runs on the hosted runtime, which needs control_plane = forge.ControlPlane {} on the same Bundle: the control plane is what provisions the instance and delivers its outputs. For a local env use `runtime = forge.IdentityOnHost {infra = \"idp\"}`"]
        [True if not _host or any i in infra { i.name == id.runtime.infra and i.engine == "zitadel" } else False, \
            "${l}.runtime = IdentityOnHost names infra '${id.runtime.infra if _host else ''}', which is not a forge.HostInfra with engine 'zitadel' in Bundle.infra. Declared infra: ${[i.name for i in infra]}"]
        [True if len(id.seed_users) == 0 or lifecycle in ["local", "ephemeral"] else False, \
            "${l}.seed_users create users with known passwords, so they are only allowed in an env that declares `lifecycle = \"local\"` or \"ephemeral\" (a real environment's users sign up or are invited). Remove them from this env, or declare the lifecycle if it really is scratch"]
        # V15: a named dev mail server is a mailpit HostInfra.
        [True if not _host or not id.runtime.mail or any i in infra { i.name == id.runtime.mail and i.engine == "mailpit" } else False, \
            "${l}.runtime = IdentityOnHost names mail '${id.runtime.mail if _host else ''}', which is not a forge.HostInfra with engine 'mailpit' in Bundle.infra. Declared infra: ${[i.name for i in infra]}"]
        # V5 / V6: a magic link is an email, and open or domain signup
        # verifies the address by email before any session.
        [True if "magic_link" not in id.methods or _idn_mail_available(id, infra) else False, \
            "${l}.methods offer \"magic_link\", but the identity can send no mail: ${_idn_no_mail_msg(id)}"]
        [True if id.signup == "invite" or _idn_mail_available(id, infra) else False, \
            "${l}.signup = \"${id.signup}\" verifies every new address by email before a session, but the identity can send no mail: ${_idn_no_mail_msg(id)}"]
        # A social client secret is read only by the identity reconciler: no
        # workload is handed it.
        [len(_readers) == 0, \
            "${_readers} read a secret that ${l}.social names as an OAuth client secret. Only the identity reconciler reads it (it is stored in the identity provider), so drop it from the workload's env"]
        # pass_tokens is dev-only until the hosted control plane carries it
        # into the login policy it delivers: on a hosted instance the hook
        # would silently never run.
        [True if _idn_rt(id) != "hosted" or all s in id.social { not _idn_passes_tokens(s) } else False, \
            "${l}.social ${[s.type for s in id.social if _idn_passes_tokens(s)]} set pass_tokens, which works only on forge.IdentityOnHost for now: the hosted control plane does not yet deliver it to the login broker, so the upstream-tokens hook would never run. Drop pass_tokens from this env"]
        [True if not id.share_with or id.share_with != env else False, \
            "${l}.share_with '${id.share_with}' is this env itself: share_with names ANOTHER env of the same project that owns the instance"]
        [len(_bad_apps) == 0, \
            "${l}.applications name workloads that are not service workloads of this env: ${_bad_apps}. An application's workload runs the sign-in endpoint. Declared: ${[w.name for w in workloads if w.kind == 'service']}"]
        [len(_bad_consumers) == 0, \
            "${l}.consumers name workloads that are not service workloads on a runtime that can reach the instance (${_idn_reach(id)}): ${_bad_consumers}"]
        [len(_idn_apps(workloads, id, env, project)) > 0 or len(_idn_consumers(workloads, id, env, project)) == 0, \
            "${l} has consumers but no application: no workload can broker a sign-in. Declare `applications`, or bind a service workload named 'api'"]
        [True if _idn_rt(id) != "host" or all m in id.machine_users { not m.key_secret } else False, \
            "${l}.machine_users key_secret/cluster apply to a hosted instance, where the control plane delivers the key. A host-run IdP keeps the key in the env's secret store: drop key_secret and cluster"]
        [True if _idn_rt(id) != "hosted" or all m in id.machine_users { m.key_secret } else False, \
            "${l}.machine_users ${[m.name for m in id.machine_users if not m.key_secret]} have no key_secret/cluster: a hosted instance delivers a machine user's key to a Secret on a connected cluster, so say which"]
    ] if not r[0]]
}

# A social provider's client, as the per-env uniqueness rule compares it: the
# literal client id, or the store entry that holds it.
_idn_social_client = lambda s: any -> str {
    s.client_id if typeof(s.client_id) == "str" else "forge.ManagedSecret ${s.client_id.name}"
}

# Every Bundle-level identity rule, as messages (empty = fine): the rules
# BETWEEN identities first, then each identity's own (_idn_bundle_errors_of).
#
#   brokers  an application belongs to one identity, so a workload is the
#            native broker of at most one (one broker token, one login URI)
#   host     a host-run IdP serves ONE instance per env (its default
#            instance), so at most one identity runs on it
#   social   an OAuth app has one callback, and each issuer has its own, so
#            two identities never share a social client
_idn_bundle_errors = lambda ids: [any], workloads: [any], infra: [any], env: str, project: str, lifecycle: any, control_plane: any -> [str] {
    _brokers = [[a.workload, id.name] for id in ids for a in _idn_apps(workloads, id, env, project) if a.kind == "native_broker"]
    _double = sorted({b[0]: 0 for b in _brokers if len({x[1]: 0 for x in _brokers if x[0] == b[0]}) > 1})
    _hosts = [i.name for i in ids if _idn_rt(i) == "host"]
    _social = [[_idn_social_client(s), id.name] for id in ids for s in id.social]
    _shared = sorted({s[0]: 0 for s in _social if len({x[1]: 0 for x in _social if x[0] == s[0]}) > 1})
    ["workload '${w}' is the native_broker of identities ${_idn_names_of(_brokers, w)}: an application belongs to one identity, so a workload brokers sign-in for at most one. Give each identity its own broker workload, and declare `applications` on each so only one names '${w}'" for w in _double] \
    + (["Bundle.identities ${_hosts} all run on forge.IdentityOnHost, but a host-run IdP serves one instance per env (its default instance, which answers only to localhost), so their issuers, keys and users would be one. Run at most one identity of this env on the host IdP"] if len(_hosts) > 1 else []) \
    + ["social client_id '${c}' is declared by identities ${_idn_names_of(_social, c)}: each issuer has its own callback, so each needs its own OAuth app" for c in _shared] \
    + [e for id in ids for e in _idn_bundle_errors_of(_idn_label(ids, id), id, workloads, infra, env, project, lifecycle, control_plane)]
}

# The identity names paired with key in pairs ([[key, name]]), sorted, once each.
_idn_names_of = lambda pairs: [any], key: str -> [str] {
    sorted({p[1]: 0 for p in pairs if p[0] == key})
}

# --- a hosted identity's mobile apps ----------------------------------------
#
# A mobile app signs in through the project's own broker (the PKCE sign-in
# handoff), so nothing is registered at the identity provider for it: the
# allowlist is the broker's, and _handoff_env delivers it as the broker's env
# on any runtime. What a HOSTED identity adds is what the control plane
# records and reports for the apps (`client_apps`), and the broker's sign-in
# ORIGIN when the env has no web frontend to derive one from
# (`login_origin_workload`). A declared app that cannot be honoured is
# refused here, naming the fix (_idn_client_app_errors): never skipped.

# The redirect scheme is a valid private-use scheme only when it starts with
# a letter and has a dot (pkg/devidp's rule).
_client_app_scheme_ok = lambda a: any -> bool {
    True if regex.match(_client_app_scheme(a), r"^[a-z][a-z0-9+.-]*\.[a-z0-9+.-]+$") else False
}

_client_app_scheme_redirect = lambda a: any -> str {
    "${_client_app_scheme(a)}:${a.redirect_path or _CLIENT_APP_REDIRECT_DEFAULT_PATH}"
}

# The apps that sign in through the identity's broker: only `sign_in = True`
# (placement and platform never imply it), the same predicate the broker's
# handoff allowlist reads (_signing_client_apps).
_idn_signing_apps = lambda apps: [any] -> [any] {
    [a for a in apps if a.sign_in]
}

# The hosted native_broker applications of ids: the ones a mobile app signs in
# through on a hosted instance.
_idn_hosted_brokers = lambda ids: [any], workloads: [any], env: str, project: str -> [any] {
    [a for id in ids if _idn_rt(id) == "hosted" for a in _idn_apps(workloads, id, env, project) if a.kind == "native_broker"]
}

_idn_workload_exposes = lambda workloads: [any], name: str -> bool {
    len([w for w in workloads if w.name == name and w.runtime and w.runtime.type == "hosted" for p in (w.ports or []) if p.expose]) > 0
}

# Whether the env serves no sign-in pages of its own, so the broker's
# built-in ones are the sign-in origin (the author turning them off, with
# BUILTIN_AUTH_PAGES = "false" on the broker, says they are served elsewhere).
_idn_broker_serves_pages = lambda workloads: [any], frontends: [any], a: any -> bool {
    _w = [w for w in workloads if w.name == a.workload]
    _off = True if _w and _w[0].env and "BUILTIN_AUTH_PAGES" in _w[0].env and typeof(_w[0].env["BUILTIN_AUTH_PAGES"]) == "str" and _w[0].env["BUILTIN_AUTH_PAGES"] == "false" else False
    True if len([f for f in frontends if f.type in ["nextjs", "vite"]]) == 0 and not _off else False
}

# The workload whose public origin is the sign-in origin of application a, or
# "" when the control plane derives it from the env's frontend, or the author
# declared a login_uri.
_idn_login_origin_workload = lambda workloads: [any], frontends: [any], apps: [any], a: any -> str {
    a.workload if a.kind == "native_broker" and not a.login_uri and _idn_signing_apps(apps) and _idn_broker_serves_pages(workloads, frontends, a) and _idn_workload_exposes(workloads, a.workload) else ""
}

_idn_client_apps_rendered = lambda apps: [any] -> [any] {
    [{
        "name": a.name
        "frontend": a.frontend if a.frontend else None
        "redirects": [_client_app_scheme_redirect(a)] if _client_app_scheme_ok(a) else None
        "native_redirects": [a.universal_link] if a.universal_link else None
    } for a in _idn_signing_apps(apps)]
}

# Match the broker's comma-or-whitespace list separators; empty when the
# workload sets none (or sets it by reference).
_idn_authored_list = lambda w: any, k: str -> [str] {
    [x for x in regex.split(str(w.env[k]), r"[,\s]+") if x] if w.env and k in w.env and typeof(w.env[k]) == "str" and w.env[k] else []
}

# What keeps a declared mobile app from signing in through a hosted identity,
# each with its fix (empty = fine). Only a HOSTED identity is judged: the dev
# loop's broker reads the same apps and an app it cannot use contributes
# nothing there.
_idn_client_app_errors = lambda ids: [any], workloads: [any], frontends: [any], apps: [any], env: str, project: str -> [str] {
    _signing = _idn_signing_apps(apps)
    _brokers = _idn_hosted_brokers(ids, workloads, env, project)
    _hosted = [id for id in ids if _idn_rt(id) == "hosted"]
    _bad_scheme = [a.name for a in _signing if not _client_app_scheme_ok(a)]
    _no_origin = sorted({a.workload: 0 for a in _brokers if _signing and not a.login_uri and _idn_broker_serves_pages(workloads, frontends, a) and not _idn_workload_exposes(workloads, a.workload)})
    _want_sch = [_client_app_scheme_redirect(a) for a in _signing if _client_app_scheme_ok(a)]
    _want_link = [a.universal_link for a in _signing if a.universal_link]
    _stale_lists = [[k, str(have), str(miss), w.name] for w in workloads for k, want in {"HANDOFF_REDIRECTS" = _want_sch, "HANDOFF_NATIVE_REDIRECTS" = _want_link} for have in [_idn_authored_list(w, k)] for miss in [[r for r in want if r not in have]] if have and miss]
    _stale = sorted({"${a.workload}: ${m[0]} lists ${m[1]} and lacks ${m[2]}": 0 for m in _stale_lists for a in _brokers if m[3] == a.workload})
    [str(r[1]) for r in [
        [len(_hosted) == 0 or len(_signing) == 0 or len(_brokers) > 0, \
            "forge.ClientApp ${[a.name for a in _signing]} (sign_in = True) sign in through the identity's broker, but a hosted identity of this env has no native_broker application, so no workload can broker the sign-in. Declare `applications`, or bind a service workload named 'api' to a runtime that can reach the instance"]
        [len(_bad_scheme) == 0 or len(_hosted) == 0, \
            "forge.ClientApp ${_bad_scheme} (sign_in = True) sign in on a hosted identity, but their app_id gives no valid private-use redirect scheme: it must be a reverse-domain name starting with a letter, e.g. com.acme.app (the scheme is the lower-cased app_id with '_' as '-'). Change the app_id, or drop sign_in = True from the app if it should not sign in"]
        [len(_no_origin) == 0, \
            "forge.ClientApp ${[a.name for a in _signing]} sign in through ${_no_origin}, and this env has no web frontend, so the broker's own pages are the sign-in origin. A hosted instance cannot know that origin: bind ${_no_origin} to forge.OnHosted {} with an exposed port (the control plane resolves its hostname), declare `login_uri` on the identity's application, or add a web frontend that serves /auth/sign-in"]
        [len(_stale) == 0, \
            "HANDOFF_REDIRECTS set by hand on a broker does not allow what forge.ClientApp declares (${_stale}). Add the missing entries, or drop the env var and let forge derive it from Bundle.client_apps"]
    ] if not r[0]]
}

_idn_first_error = lambda errs: [str] -> str {
    errs[0] if errs else ""
}

# The config field an output fills for c, and its env var.
_idn_field = lambda c: any, o: str -> str {
    _f = {
        "audience" = c.fields.audience
        "broker_token" = c.fields.broker_token
        "client_id" = c.fields.client_id
        "idp_base" = c.fields.idp_base
        "issuer" = c.fields.issuer
        "jwks" = c.fields.jwks
        "login_policy" = c.fields.login_policy
        "login_uri" = c.fields.login_uri
        "redirect_uri" = c.fields.redirect_uri
        "roles_claim" = c.fields.roles_claim
        "scopes" = c.fields.scopes
    } if c.fields else {}
    _f[o] or IDENTITY_FIELDS[o]
}
_idn_envname = lambda c: any, o: str -> str {
    _idn_field(c, o).upper()
}

# Which lowering a referrer on rt gets: "store" (a host-run identity), "managed"
# (a hosted referrer), "secret" (a cluster referrer of a hosted identity).
_idn_lowering = lambda id: any, rt: any -> str {
    "store" if _idn_rt(id) == "host" else ("managed" if rt.type == "hosted" else "secret")
}

# --- the Secrets the control plane delivers ---------------------------------

_idn_cluster_consumers = lambda workloads: [any], id: any, env: str, project: str -> [any] {
    [c for c in _idn_consumers(workloads, id, env, project) if _idn_workload(workloads, c.workload) and _idn_workload(workloads, c.workload).runtime.type == "cluster"]
}

_idn_cps = lambda workloads: [any], id: any, env: str, project: str -> [ControlPlaneSecret] {
    _apps = _idn_apps(workloads, id, env, project)
    _cc = _idn_cluster_consumers(workloads, id, env, project) if _idn_rt(id) == "hosted" else []
    _targets = {"${_idn_workload(workloads, c.workload).runtime.target.cluster}/${_idn_workload(workloads, c.workload).runtime.target.namespace}": _idn_workload(workloads, c.workload).runtime.target for c in _cc}
    _keys = lambda t: any -> [str] {
        sorted({k: 0 for k in ["AUDIENCE", "ISSUER", "SCOPES"] + [k for c in _cc for a in _apps if c.application == a.name and "${_idn_workload(workloads, c.workload).runtime.target.cluster}/${_idn_workload(workloads, c.workload).runtime.target.namespace}" == "${t.cluster}/${t.namespace}" for k in _idn_app_keys(a) + (["LOGIN_POLICY"] if a.kind == "native_broker" and _idn_declares_login_policy(id) else [])]})
    }
    ([ControlPlaneSecret {
        name = _idn_secret(id)
        cluster = t
        kind = "identity"
        keys = _keys(t)
        required = True
        reason = "managed identity '${id.name}' outputs (issuer, audience, applications)"
    } for _, t in _targets] if _targets else []) \
    + [ControlPlaneSecret {
        name = _idn_secret(id) + "-jwks"
        cluster = t
        kind = "identity_jwks"
        keys = ["jwks.json"]
        reason = "managed identity '${id.name}' signing-key snapshot (the fallback when the issuer is unreachable at boot)"
    } for _, t in _targets] \
    + [ControlPlaneSecret {
        name = m.key_secret
        cluster = m.cluster
        kind = "identity_machine_key"
        keys = ["key.json"]
        reason = "managed identity '${id.name}' machine user '${m.name}'"
    } for m in id.machine_users if m.key_secret and _idn_rt(id) == "hosted"]
}

# The author's control-plane secrets plus the ones each identity derives, in
# the order the identities are declared. ids is _idn_all's list.
_cps_decl = lambda workloads: [any], ids: [any], env: str, project: str, declared: [ControlPlaneSecret] -> [ControlPlaneSecret] {
    declared + [s for id in ids for s in _idn_cps(workloads, id, env, project)]
}

# --- lowering: an output as an env value ------------------------------------

_idn_key = lambda o: str, app: str -> str {
    "JWKS" if o == "jwks" else ("LOGIN_POLICY" if o == "login_policy" else {
        "audience" = "AUDIENCE"
        "issuer" = "ISSUER"
        "idp_base" = "ISSUER"
        "scopes" = "SCOPES"
        "client_id" = "${_idn_tok(app)}_CLIENT_ID"
        "redirect_uri" = "${_idn_tok(app)}_REDIRECT_URI"
        "login_uri" = "${_idn_tok(app)}_LOGIN_URI"
        "broker_token" = "${_idn_tok(app)}_BROKER_TOKEN"
    }[o] if o in ["audience", "issuer", "idp_base", "scopes", "client_id", "redirect_uri", "login_uri", "broker_token"] else "")
}

# The identity an IdentityRef reads: the one it names, else the env's only
# one. With several, an unnamed ref is ambiguous, and the refusal lists the
# names to choose from.
_idn_ref_target = lambda v: any, where: str, bundle: Bundle -> any {
    _ids = _idns(bundle)
    assert len(_ids) > 0, "${where}: forge.IdentityRef needs Bundle.identity (forge.ManagedIdentity): there is no identity to read ${v.output} from"
    assert v.identity or len(_ids) == 1, "${where}: forge.IdentityRef(${v.output}) is ambiguous: this env declares identities ${[i.name for i in _ids]}; set identity = \"<name>\""
    _m = [i for i in _ids if i.name == v.identity] if v.identity else _ids
    assert len(_m) > 0, "${where}: forge.IdentityRef names identity '${v.identity}', which this env does not declare (declared: ${[i.name for i in _ids]})"
    _m[0]
}

# An IdentityRef as the value its referrer reads. Only called with a bundle
# that declares an identity. `roles_claim` is a literal, and the rest lower to
# the channel the referrer's runtime reads (see _idn_lowering).
_idn_resolve = lambda v: any, where: str, rt: any, bundle: Bundle -> any {
    _id = _idn_ref_target(v, where, bundle)
    _apps = _idn_apps(bundle.workloads, _id, bundle.env, bundle.project)
    _app = v.application or (_apps[0].name if len(_apps) == 1 else "")
    assert v.output not in IDENTITY_APP_OUTPUTS or _app, "${where}: forge.IdentityRef output '${v.output}' belongs to an application: name one with `application = ...` (declared: ${[a.name for a in _apps]})"
    _kind = _idn_lowering(_id, rt)
    _k = _idn_key(v.output, _app)
    _snap = v.output == "jwks"
    # OPTIONAL outputs: the snapshot is a fallback, and the login policy is
    # the expand step (a control plane that does not write it yet must not
    # keep the broker from starting; the broker then serves the legacy policy).
    _opt = _snap or v.output == "login_policy"
    _name = IDENTITY_MANAGED_PREFIX + _idn_tok(_id.name) + "_" + _k
    _secret = _idn_secret(_id) + ("-jwks" if _snap else "")
    _skey = "jwks.json" if _snap else _k
    _managed = _TManagedIdSecret {name = _name, optional = True if _opt else Undefined}
    _cluster = _TIdSecretRef {name = _secret, key = _skey, optional = True if _opt else Undefined}
    _store = _TIdSecretRef {name = _idn_secret(_id), key = _k, optional = True if _opt else Undefined}
    "auto" if v.output == "roles_claim" else (_managed if _kind == "managed" else (_cluster if _kind == "secret" else _store))
}

# What the identity hand-set values would collide with.
_idn_hand_set = lambda env: {str:}, k: str -> bool {
    _t = typeof(env[k]) if k in env else "none"
    False if _t == "none" else ((env[k] != "") if _t == "str" else (False if _t == "IdentityRef" else (not env[k].store_key if _t == "SecretRef" else True)))
}

# The consumer entry of identity id for workload w that is projected into it
# (none for a deliver_only consumer): a list of at most one.
_idn_cs_of = lambda w: any, id: any, bundle: Bundle -> [IdentityConsumer] {
    [c for c in _idn_consumers(bundle.workloads, id, bundle.env, bundle.project) if c.workload == w.name and not c.deliver_only]
}

# The identities whose outputs are projected into w, in declaration order.
_idn_of = lambda w: any, bundle: Bundle -> [any] {
    [id for id in _idns(bundle) if len(_idn_cs_of(w, id, bundle)) > 0]
}

# Where a cluster consumer's identity FILES are mounted: IDENTITY_DIR and
# IDENTITY_JWKS_DIR, plus "--<name>" for an identity other than the default
# one ("identity") when the workload reads files of several. A workload that
# reads one identity mounts exactly as it always did, whatever its name.
#
# The separator is "--" because a name starts with a letter: the default
# pair is forge-identity and forge-identity-jwks, a named pair
# forge-identity--<name> and forge-identity-jwks--<name>, and no name can
# make one of those another (a single "-" did: an identity named "jwks"
# mounted its broker token as forge-identity-jwks, the default's snapshot).
# Volume names and mount paths share the suffix, so both stay disjoint.
_idn_dir_suffix = lambda w: any, id: any, rt: any, bundle: Bundle -> str {
    _files = [i for i in _idn_of(w, bundle) if _idn_lowering(i, rt) == "secret"]
    "--" + id.name if len(_files) > 1 and id.name != "identity" else ""
}

_idn_entries = lambda c: any, id: any, rt: any, bundle: Bundle, sfx: str -> {str:} {
    _apps = _idn_apps(bundle.workloads, id, bundle.env, bundle.project)
    _outs = _idn_outputs(c, _apps, id)
    _files = ["broker_token", "jwks"] if _idn_lowering(id, rt) == "secret" else []
    {
        _idn_envname(c, o): ("auto" if o == "roles_claim" else IdentityRef {output = o, application = c.application, identity = id.name}) for o in _outs if o not in _files
    } | {
        "${_idn_envname(c, o)}_FILE": (IDENTITY_DIR + sfx + "/broker_token" if o == "broker_token" else IDENTITY_JWKS_DIR + sfx + "/jwks.json") for o in _outs if o in _files
    }
}

# The env a consumer is given, after refusing a field the author also set,
# and a field two identities would both fill.
_idn_env = lambda w: any, rt: any, bundle: Bundle -> {str:} {
    _all = _idns(bundle)
    _ids = _idn_of(w, bundle)
    _env = w.env if w.env else {}
    _by = lambda id: any -> str {
        "Bundle.identity" if len(_all) == 1 else "Bundle.identities[${id.name}]"
    }
    _clash = ["${_idn_envname(c, o)} (config field ${_idn_field(c, o)})" for id in _ids for c in _idn_cs_of(w, id, bundle) for o in _idn_outputs(c, _idn_apps(bundle.workloads, id, bundle.env, bundle.project), id) if o in IDENTITY_CONFLICT_OUTPUTS and _idn_hand_set(_env, _idn_envname(c, o))]
    _first = [id for id in _ids for c in _idn_cs_of(w, id, bundle) for o in _idn_outputs(c, _idn_apps(bundle.workloads, id, bundle.env, bundle.project), id) if o in IDENTITY_CONFLICT_OUTPUTS and _idn_hand_set(_env, _idn_envname(c, o))]
    assert len(_clash) == 0, "workload '${w.name}' sets ${_clash} by hand AND ${_by(_first[0]) if _first else 'Bundle.identity'} fills it. One source per field: drop the value from the workload's env / deploy/kcl/${bundle.env or '<env>'}/config.k and let the identity supply it, or remove Bundle.identity to bring your own issuer"
    _per = [[id.name, _idn_entries(_idn_cs_of(w, id, bundle)[0], id, rt, bundle, _idn_dir_suffix(w, id, rt, bundle))] for id in _ids]
    _keys = [k for p in _per for k, _ in p[1]]
    _dups = sorted({k: 0 for k in _keys if len([x for x in _keys if x == k]) > 1})
    _msg = ["${k} (from identities ${[p[0] for p in _per if k in p[1]]})" for k in _dups]
    _other = _ids[len(_ids) - 1].name if _ids else "<name>"
    assert len(_dups) == 0, "workload '${w.name}' consumes identities ${[i.name for i in _ids]}, and more than one fills ${_msg}. One config field has one source: on one of them, map those outputs onto other config fields, e.g. `forge.IdentityConsumer {workload = \"${w.name}\", fields = forge.IdentityFields {issuer = \"${regex.replace(_other, '-', '_')}_jwt_issuer\", audience = \"${regex.replace(_other, '-', '_')}_jwt_audience\", ...}}` in that identity's consumers, or list them in its `omit`"
    {k: v for p in _per for k, v in p[1]}
}

# The env vars an identity FILE output replaces: the file wins, so the plain
# variable a config projection (or a hand) left behind must not stay beside it.
_idn_shadowed = lambda w: any, rt: any, bundle: Bundle -> [str] {
    [_idn_envname(c, o) for id in _idn_of(w, bundle) if _idn_lowering(id, rt) == "secret" for c in _idn_cs_of(w, id, bundle) for o in ["broker_token", "jwks"] if o in _idn_outputs(c, _idn_apps(bundle.workloads, id, bundle.env, bundle.project), id)]
}

# The Secret volumes a cluster consumer re-reads the broker token and the JWKS
# snapshot from. Whole-directory mounts: the kubelet refreshes them in place.
# The identity Secret is NOT optional, so the pod waits for the first delivery;
# the snapshot is a fallback, so its Secret is. One pair per identity the
# workload reads, named and mounted with _idn_dir_suffix.
_idn_volumes = lambda w: any, rt: any, bundle: Bundle -> [tiers.Volume] {
    [v for id in _idn_of(w, bundle) if rt.type == "cluster" and _idn_rt(id) == "hosted" for v in _idn_volumes_of(_idn_cs_of(w, id, bundle)[0], id, bundle, _idn_dir_suffix(w, id, rt, bundle))]
}

_idn_volumes_of = lambda c: any, id: any, bundle: Bundle, sfx: str -> [tiers.Volume] {
    _outs = _idn_outputs(c, _idn_apps(bundle.workloads, id, bundle.env, bundle.project), id)
    ([tiers.Volume {
        name = "forge-identity" + sfx
        mountPath = IDENTITY_DIR + sfx
        readOnly = True
        source = tiers.VolumeSource {secret = tiers.SecretVolumeSource {
            name = _idn_secret(id)
            items = [tiers.KeyToPath {key = _idn_key("broker_token", c.application), path = "broker_token"}]
        }}
    }] if "broker_token" in _outs else []) + ([tiers.Volume {
        name = "forge-identity-jwks" + sfx
        mountPath = IDENTITY_JWKS_DIR + sfx
        readOnly = True
        source = tiers.VolumeSource {secret = tiers.SecretVolumeSource {
            name = _idn_secret(id) + "-jwks"
            optional = True
            items = [tiers.KeyToPath {key = "jwks.json", path = "jwks.json"}]
        }}
    }] if "jwks" in _outs else [])
}

# --- the shape's identity ---------------------------------------------------

_idn_managed_names = lambda b: Bundle, _id: any -> [str] {
    _apps = _idn_apps(b.workloads, _id, b.env, b.project)
    _hosted = [c for c in _idn_consumers(b.workloads, _id, b.env, b.project) if _idn_workload(b.workloads, c.workload) and _idn_workload(b.workloads, c.workload).runtime.type == "hosted"] if _idn_rt(_id) == "hosted" else []
    sorted({IDENTITY_MANAGED_PREFIX + _idn_tok(_id.name) + "_" + _idn_key(o, c.application): 0 for c in _hosted for o in _idn_outputs(c, _apps, _id) if o != "roles_claim"})
}

_render_identity = lambda b: Bundle, _id: any -> any {
    _apps = _idn_apps(b.workloads, _id, b.env, b.project)
    _dl = [s for s in _idn_cps(b.workloads, _id, b.env, b.project) if s.kind in IDENTITY_SECRET_KINDS]
    # The forge.Email the identity's mail is sent as (email.sender), if any.
    _snd = _idn_sender(_id, b.emails)
    _snd_rt = _email_rt(_snd) if _snd else ""
    {
        "name": _id.name
        "runtime": _idn_rt(_id)
        "share_with": _id.share_with if _id.share_with else None
        "project_name": _id.project_name if _id.project_name else None
        "login": {"mode": _id.login.mode}
        "public": (_id.public or _id.login.mode == "hosted") or None
        "domain": _id.domain if _id.domain else None
        "roles": [{
            "key": r.key
            "display_name": r.display_name if r.display_name else None
            "group": r.group if r.group else None
            "members_from": r.members_from
            "members": r.members if r.members else None
        } for r in _id.roles]
        "applications": [{
            "name": a.name
            "workload": a.workload
            "kind": a.kind
            "redirect_uris": a.redirect_uris if a.redirect_uris else None
            "logout_uris": a.logout_uris if a.logout_uris else None
            "login_uri": a.login_uri if a.login_uri else None
            if _idn_rt(_id) == "hosted" and _idn_login_origin_workload(b.workloads, b.frontends, _all_client_apps(b), a):
                "login_origin_workload": _idn_login_origin_workload(b.workloads, b.frontends, _all_client_apps(b), a)
        } for a in _apps]
        "consumers": [{
            "workload": c.workload
            "application": c.application if c.application else None
            "fields": ({o: _idn_field(c, o) for o in IDENTITY_OUTPUTS if c.fields and _idn_field(c, o) != IDENTITY_FIELDS[o]} or None) if c.fields else None
            "deliver_only": True if c.deliver_only else None
            "omit": sorted(c.omit) if c.omit else None
        } for c in _idn_consumers(b.workloads, _id, b.env, b.project)]
        "machine_users": [{
            "name": m.name
            "roles": m.roles if m.roles else None
            "key_secret": {
                "name": m.key_secret
                "namespace": m.cluster.namespace
                "cluster": m.cluster.cluster
                "connected_cluster": _cps_connected(m.cluster.cluster, m.cluster, b.workloads, b.cluster_target, b.connected_clusters)
            } if m.key_secret else None
        } for m in _id.machine_users]
        "smtp": {
            "host": _id.smtp.host
            "port": _id.smtp.port
            "user": _id.smtp.user if _id.smtp.user else None
            "sender": _id.smtp.sender
            "password_secret": _id.smtp.password.name
        } if _id.smtp else ({
            # An email.sender on forge.EmailOnSMTP is that relay, lowered to
            # the block every reader of `smtp` already handles.
            "host": _snd.runtime.host
            "port": _snd.runtime.port
            "user": _snd.runtime.username if _snd.runtime.username else None
            "sender": "${_idn_sender_local(_id, _snd)}@${_snd.domain}"
            "password_secret": _snd.runtime.password.name
        } if _snd_rt == "smtp" else None)
        "seed_users": [{
            "email": u.email
            "roles": u.roles if u.roles else None
            "password_secret": u.password_secret.name if u.password_secret else None
        } for u in _id.seed_users]
        "deliveries": [{
            "kind": s.kind
            "name": s.name
            "namespace": _cps_ns(s)
            "cluster": s.cluster.cluster
            "connected_cluster": _cps_connected(s.cluster.cluster, s.cluster, b.workloads, b.cluster_target, b.connected_clusters)
        } for s in _dl]
        "managed_secrets": _idn_managed_names(b, _id) or None
        # The mobile apps a HOSTED identity's broker signs in (forge.ClientApp):
        # what the control plane records and reports. Present only where
        # there is one, so an env without apps renders as it did.
        if _idn_rt(_id) == "hosted" and len(_idn_hosted_brokers([_id], b.workloads, b.env, b.project)) > 0 and _idn_signing_apps(_all_client_apps(b)):
            "client_apps": _idn_client_apps_rendered(_all_client_apps(b))
        # v2. Each key is emitted only when its field leaves the default, so a
        # declaration that uses none of them renders, and hashes, exactly as
        # it did before they existed.
        if _id.owners:
            "owners": sorted({o.lower(): 0 for o in _id.owners})
            "owner_role": _id.owner_role
        if _idn_declares_signup(_id):
            "signup": {
                "mode": _id.signup
                "domains": _id.signup_domains if _id.signup_domains else None
                "role": _id.signup_role if _id.signup_role else None
            }
        # Whenever the declaration takes over the login policy, so `[]` with
        # social (social sign-in only) is told apart from the default.
        if _idn_declares_login_policy(_id):
            "methods": _id.methods
        if _id.passkey_rp_id:
            "passkey_rp_id": _id.passkey_rp_id
        if _id.social:
            "social": [{
                "type": s.type
                "client_id": s.client_id if typeof(s.client_id) == "str" else None
                "client_id_secret": s.client_id.name if typeof(s.client_id) != "str" else None
                "client_secret_secret": _idn_social_secret(s).name
                "scopes": s.scopes
                # Only when on, so a shape without it is unchanged.
                if _idn_passes_tokens(s):
                    "pass_tokens": True
                if s.type == "apple":
                    "team_id": s.team_id
                    "key_id": s.key_id
            } for s in _id.social]
        if _id.email:
            "email": {
                "delivery": _id.email.delivery
                "from_name": _idn_sender_from_name(_id, _snd) or None
                # With smtp, smtp.sender is the From (V13); an email.sender
                # on SMTP is lowered to smtp, so the same holds.
                "from_local": _idn_sender_local(_id, _snd) if not _id.smtp and _snd_rt != "smtp" else None
                "reply_to": _idn_sender_reply_to(_id, _snd) or None
                # A hosted sender: the control plane resolves the domain
                # it may send from (the org's verified sending domains).
                if _snd_rt == "hosted":
                    "sender": {"name": _snd.name, "domain": _snd.domain or None}
            }
        if _idn_dev_mail_of(_id, b.emails, b.infra):
            "dev_mail": _idn_dev_mail_of(_id, b.emails, b.infra)
        # A Go duration, so the control plane parses it as it is.
        if _id.code_lifetime:
            "code_lifetime": str(_idn_code_lifetime_minutes(_id.code_lifetime)) + "m"
        # Only when declared, so a shape without it is unchanged.
        if _id.user_id_format:
            "user_id_format": _id.user_id_format
    }
}

# ---------------------------------------------------------------------------
# forge.WorkloadURL resolution (lib/workload_url.k has the order).
# ---------------------------------------------------------------------------

# The URL a reference resolves to at render, or a refusal naming it.
_require_workload_url = lambda name: str, where: str, bundle: Bundle, from_host: str = "localhost" -> str {
    _names = _env_names(bundle.workloads, bundle.infra, bundle.frontends)
    assert name in _names, \
        "${where}: forge.WorkloadURL names workload '${name}', which this environment does not declare. " \
        + "Declared workloads: " + ", ".join(_names) + "."
    _url = wurl_lib.resolve(name, bundle, from_host)
    assert _url, \
        "${where}: forge.WorkloadURL '${name}' has no URL forge can know at render time. " \
        + "Give it one: an HTTPRoute to it, a custom domain on its exposed port, `listen_ports` on its host runtime " \
        + "(forge env up assigns an undeclared host port only after rendering), or a frontend `port`."
    _url
}

# A HOSTED referrer keeps the reference, and the control plane resolves it
# against what IT runs. So the target must be hosted too: a host process or
# a cluster you operate is unreachable from the platform.
_require_hosted_url_target = lambda name: str, where: str, bundle: Bundle -> str {
    _names = _env_names(bundle.workloads, bundle.infra, bundle.frontends)
    assert name in _names, \
        "${where}: forge.WorkloadURL names workload '${name}', which this environment does not declare. " \
        + "Declared workloads: " + ", ".join(_names) + "."
    _hosted = _hosted_names(bundle.workloads, [], bundle.frontends)
    assert name in _hosted, \
        "${where}: forge.WorkloadURL names '${name}', which does not run on the hosted runtime. A hosted workload's references are resolved by the control plane against workloads IT runs, and it cannot reach a host process or a cluster you operate. Bind '${name}' to forge.OnHosted {} too, or pass its URL as a literal value."
    name
}

# ---------------------------------------------------------------------------
# The workload lowering.
# ---------------------------------------------------------------------------

# The registry-less artifact name a forge-built workload is built into —
# the build-state / release-ledger key, and the repository its build pushes to.
# "" when forge builds nothing for it.
#
# A declared image names it, with any `:tag` stripped: `reliant:e2e` is built
# as IMAGE=reliant, TAG=e2e (the Go build side reads the tag back off the
# resolved spec.image). It used to fall back to the output_name / workload
# name for ANY tagged image, so the build pushed `<registry>/<name>:<env tag>`
# while the deploy pulled `<registry>/reliant:e2e` — ErrImagePull. Only an
# UNSET image derives the name from the build.
#
# A build-only ShellBuild with neither an image nor an output_name never
# invents a placeholder image, even with no declared file outputs. A build-only
# GoBuild/ShellBuild can instead declare file outputs; those are recorded by
# hash and need no image when the workload declares none.
_artifact = lambda w: any -> str {
    "" if _shell_builds_no_image(w) or _files_only(w) else \
    ((img_lib.repository(w.image) if w.image \
        else (w.build.output_name if w.build.output_name else w.name)) if w.build else "")
}

_shell_builds_no_image = lambda w: any -> bool {
    bool(w.build and not w.image and w.build.type == "shell" and not w.build.output_name \
        and _bound_runtime(w).type == "build-only")
}

# A workload whose artifact is the files its build declares, not an image:
# built and never run (BuildOnly), or shipped by the author's tooling
# (OnExternal: an app build, a function bundle, addressed by the file's
# version — deploy/external). It renders no image, so nothing is pushed,
# resolved or required to name a registry for it.
_files_only = lambda w: any -> bool {
    bool(w.build and not w.image and w.build.outputs and w.build.type in ["go", "shell"] \
        and _bound_runtime(w).type in ["build-only", "external"])
}

# The build identity: the registry-less artifact plus the tag the workload's
# own image pins, if it pins one ("workspace-base:dev-per-daemon", "api"). It
# is a fact about the BUILD, so it is the same on every runtime — a BuildOnly
# or host workload's spec.image resolves no pull ref, and a pin read back off
# spec.image was silently lost there. "" when forge builds nothing for it.
_build_image = lambda w: any -> str {
    _name = _artifact(w)
    _tail = w.image[w.image.rfind("/") + 1:] if w.image else ""
    (_name + _tail[_tail.rfind(":"):] if _name and w.image and "@" not in w.image and ":" in _tail else _name)
}

# A build cannot produce a digest chosen in advance: a digest names bytes
# that already exist. Building to some tag the deploy then ignores, or
# skipping the declared build, would each leave the declaration lying, so a
# forge-built workload pinned to a digest is refused.
_check_built_digest = lambda w: any -> bool {
    assert not (w.build and w.image and "@" in w.image), \
        "workload '${w.name}': image '${w.image}' pins a digest, but the workload also declares a build. " \
        + "A build cannot produce a pre-chosen digest. Drop `build` to run that exact image, or drop the " \
        + "digest (pin a tag, or leave it unpinned) so the image is the one forge builds; " \
        + "`forge env deploy` pins what the build pushed by digest itself."
    True
}

# A workload's image must name its own registry, because the registry is
# declared THERE and nowhere else — no env-level field supplies one. An image
# with no host is an incomplete declaration, so it is refused at render,
# naming the workload and the runtime that needs it, rather than rendering a
# reference the kubelet resolves against Docker Hub and cannot pull.
#
# The two runtimes that PULL an image get different runbooks, because the
# registry an author should name is a different question on each.
# `image` may be "" for a runtime that resolves none (a host or compose
# workload, or a cluster workload forge builds nothing for); there is no
# reference to check, so both asserts stay inert.
_check_image_names_registry = lambda w: any, rt: any, image: str -> bool {
    assert not (image and rt.type in ["cluster", "external"] and not img_lib.has_registry_host(image)), \
        "workload '${w.name}': image '${image}' names no registry host, and it is bound to a ${rt.type} runtime " \
        + "that must pull it. The registry is part of the image: declare the full reference on the workload, e.g. " \
        + "`image = \"ghcr.io/<owner>/${image}\"` (or `localhost:5051/${image}` for a k3d-local registry). " \
        + "There is no env-level registry — a ClusterTarget declares the cluster, namespace and platform; " \
        + "the workload declares what to pull."
    # forge.OnHosted DELIBERATELY DOES NOT REQUIRE A HOST (ADR-0003 F1).
    #
    # The registry lives on the image for every runtime whose registry the
    # AUTHOR chooses. A hosted workload is the one case where they do not: the
    # control plane admits images from exactly one subtree,
    # `<registry_base>/<org>`, and refuses every other — so a hosted author
    # writing a host was transcribing a value the platform already knew, and
    # getting it wrong produced a publish-time refusal.
    #
    # So a bare hosted image renders as-is and forge resolves it against the
    # base the control plane reports (internal/cli: resolveHostedImageBase).
    # It is NOT resolved here, because KCL has no network and a render must
    # stay an offline, reproducible projection — the full reference appears in
    # the build's push plan and in the deploy's pinned spec, both of which
    # read the base from the ensure they already make.
    True
}

# The image a runtime runs, resolved per runtime (module docstring). The
# author's registry is kept verbatim; forge contributes the tag and digest.
_spec_image = lambda w: any, rt: any, bundle: Bundle -> str {
    _name = w.image if w.image else _artifact(w)
    assert _check_image_names_registry(w, rt, _name)
    workload_image_ref_for(w.name, "container:" + w.name, _name, bundle.image_tag) if rt.type in ["cluster", "external"] and _name \
        else (_name if rt.type == "hosted" else "")
}

# Whether an env entry is a plain string that tiers.EnvVar accepts, by that
# schema's own rules, so it needs no schema instance to be written down. Such
# entries are nearly all of a large environment's thousands of variables, and
# building an instance of each took a noticeable part of the render.
_env_is_plain = lambda name: str, v: any -> bool {
    typeof(v) == "str" and len(name) <= 253 and len(v) <= 32768 and regex.match(name, "^[A-Za-z_][A-Za-z0-9_]*$")
}

# The spec, as the generated tiers.Workload. `rt` is the resolved runtime and
# `env` the workload's _effective_env. Its env holds the entries that are not
# plain, which is where a refused one is refused, and always the first entry,
# so that it is empty only when `env` is. _spec_json writes the full list.
_spec = lambda w: any, rt: any, bundle: Bundle, env: {str:} -> any {
    _first = [k for k in env][0] if env else ""
    _TWorkload {
        kind = w.kind
        image = _spec_image(w, rt, bundle) or "-"
        command = w.command
        args = w.args
        replicas = w.replicas
        autoscale = w.autoscale
        if w.resources:
            resources = w.resources
        env = [_env_var(k, v, "workload '${w.name}' env ${k}", rt, bundle) for k, v in env if k == _first or not _env_is_plain(k, v)] if env else Undefined
        smtpServers = _smtp_servers(w, rt, bundle) or Undefined
        ports = ((w.ports or []) + _admin_ports(w, rt, bundle)) or w.ports
        probes = _default_probes(w)
        storageGiB = w.storageGiB
        schedule = w.schedule
        before = w.before
        deployPhase = w.deployPhase
        namespacedRBAC = w.namespacedRBAC
        clusterRBAC = w.clusterRBAC
        configRead = w.configRead
        crds = w.crds
        group = w.group
        version = w.version
        leaderElection = w.leaderElection
        serviceAccount = w.serviceAccount
        serviceAccountAnnotations = w.serviceAccountAnnotations
        sidecars = [s | {image = workload_image_ref_for(w.name, ("init:" if s.native else "container:") + s.name, s.image, bundle.image_tag)} for s in w.sidecars] if w.sidecars else Undefined
        volumes = ((w.volumes if w.volumes else []) + _cps_volume(w, rt, bundle) + _idn_volumes(w, rt, bundle) + _admin_volumes(w, rt, bundle)) or Undefined
        nodeSelector = w.nodeSelector
        tolerations = w.tolerations
        podAnnotations = w.podAnnotations
        priorityClassName = w.priorityClassName
        enableServiceLinks = w.enableServiceLinks
        strategy = w.strategy
        securityContext = w.securityContext
        terminationGracePeriodSeconds = w.terminationGracePeriodSeconds
        preStopSeconds = w.preStopSeconds
        activeDeadlineSeconds = w.activeDeadlineSeconds
        backoffLimit = w.backoffLimit
        successfulJobsHistoryLimit = w.successfulJobsHistoryLimit
        failedJobsHistoryLimit = w.failedJobsHistoryLimit
        ttlSecondsAfterFinished = w.ttlSecondsAfterFinished
        concurrencyPolicy = w.concurrencyPolicy
        startingDeadlineSeconds = w.startingDeadlineSeconds
        timeZone = w.timeZone
    }
}

# The spec JSON: the generated projection, with the placeholder image of a
# runtime that runs none emptied. (tiers.Workload requires an image, which is
# right for the wire; host / compose / build-only have none to state.)
_spec_json = lambda w: any, rt: any, bundle: Bundle -> {str:} {
    _env = _effective_env(w, rt, bundle)
    _j = tiers.workload_json(_spec(w, rt, bundle, _env))
    _built = {e.name: e for e in _j.env} if _env else {}
    _env_json = [_built[k] if k in _built else {"name": k, "value": v} for k, v in _env]
    {k: ("" if k == "image" and v == "-" else (_env_json if k == "env" else v)) for k, v in _j}
}

_render_runtime = lambda w: any, rt: any, bundle: Bundle -> any {
    {
        "type": "host"
        "runner": rt.runner
        "air_config": rt.air_config if rt.air_config else None
        "working_dir": rt.working_dir if rt.working_dir else None
        # `is not Undefined`, NOT truthiness: an explicitly EMPTY list means
        # "binds nothing" and must reach Go distinct from "not declared".
        "listen_ports": rt.listen_ports if rt.listen_ports is not Undefined else None
        "startup_after": rt.startup_after
        "delve_port": rt.delve_port
    } if rt.type == "host" else ({
        "type": "compose"
        "service": rt.service if rt.service else w.name
        "file": rt.file
        "env_file": rt.env_file if rt.env_file else None
        "wait": rt.wait
        "wait_timeout": rt.wait_timeout
        "shared": rt.shared
        # Emitted only when set, so an env that never says `optional` renders
        # byte-identically to what it did before the field.
        } | ({"optional": True} if rt.optional else {}) | {
        # The compose PROCESS env: the workload's literal env under the
        # runtime's own (the runtime block is the more specific statement).
        # A BucketRef (an LLMRef, an EmailRef, a KeyValueStoreRef) resolves to its literal here, so the
        # compose file can hand it to the container
        # (`UPLOADS_ENDPOINT: ${UPLOADS_ENDPOINT}`).
        "env": {k: v for k, v in w.env if typeof(v) == "str"} | _compose_bucket_env(w, rt, bundle) | _compose_llm_env(w, rt, bundle) | _compose_email_env(w, rt, bundle) | _compose_kvs_env(w, rt, bundle) | rt.env
    } if rt.type == "compose" else ({
        "type": "cluster"
        "cluster": rt.target.cluster
        "namespace": rt.target.namespace
        "connected_cluster": rt.target.connected_cluster if rt.target.connected_cluster else None
        "domain": rt.target.domain if rt.target.domain else None
        "platform": rt.target.platform if rt.target.platform else None
        "image_pull_secrets": rt.target.image_pull_secrets if rt.target.image_pull_secrets else []
    } if rt.type == "cluster" else ({
        "type": "hosted"
        "platform": rt.platform
    } if rt.type == "hosted" else ({
        # The hooks are argv, rendered verbatim; an unset hook is null so Go
        # tells "no hook" from an empty list (which the schema refuses).
        "type": "external"
        "status": rt.status if rt.status else None
        "plan": rt.plan if rt.plan else None
        "deploy": rt.deploy if rt.deploy else None
        "health": rt.health if rt.health else None
        "env": rt.env
        "pass_env": rt.pass_env
        "working_dir": rt.working_dir if rt.working_dir else None
        "timeout": rt.timeout
        "platform": rt.platform
        "irreversible": rt.irreversible if rt.irreversible else None
        "from_commit": True if rt.from_commit else None
    } if rt.type == "external" else {
        "type": "build-only"
        "build_variants": [_render_build_variant(bv) for bv in rt.build_variants]
    }))))
}

# One output.workloads[] entry. Runs the runtime mask first.
_lower = lambda w: any, bundle: Bundle -> any {
    _rt = _bound_runtime(w)
    _bad = _mask_violations(w, _rt)
    assert len(_bad) == 0, "workload '${w.name}' cannot run on the ${_rt.type} runtime:\n  - " + "\n  - ".join(_bad)
    assert _check_built_digest(w)
    {
        "name": w.name
        "kind": w.kind
        "image": _artifact(w)
        "build_image": _build_image(w) or None
        # The images this workload runs that forge does not build, AS
        # DECLARED: spec.image has the env's tag appended to an untagged one,
        # and a release of an env that builds nothing pins declarations.
        # Emitted only when forge asks, so the contract of any other render
        # is unchanged.
        if option("forge_published_images") and ((w.image and not w.build) or w.sidecars):
            "published_images": ([w.image] if w.image and not w.build else []) + [s.image for s in (w.sidecars or [])]
        "build": _render_build(w.build)
        if w.release_dependencies is not Undefined:
            "release_dependencies": w.release_dependencies
        "release_inputs": {k: workload_image_ref_for(w.name, "input:" + k, v, bundle.image_tag) for k, v in w.release_inputs}
        "runtime": _render_runtime(w, _rt, bundle)
        "spec": _spec_json(w, _rt, bundle)
    } | ({"flow_checks": [{"path": c.path, "description": c.description or None, "name": c.name or None} for c in w.flow_checks]} if w.flow_checks else {}) \
      | ({"delivery_unit": w.delivery_unit} if w.delivery_unit else {}) \
      | ({"requires": w.requires} if w.requires else {}) \
      | ({"test_lanes": _render_test_lanes(w.test_lanes)} if w.test_lanes else {}) \
      | ({"skew": _render_workload_skew(w)} if w.skew else {})
}

# Workload.test_lanes by name (unique: Workload's check), so the shape does
# not depend on the order they were declared in.
_render_test_lanes = lambda lanes: [TestLane] -> [any] {
    _by = {l.name: {"name": l.name, "required": l.required} for l in lanes}
    [_by[n] for n in sorted(_by)]
}

# A workload's WorkloadSkew, checked and rendered. Rendered only when
# declared, so every other workload renders byte-identically. Pinning is
# declared in the schema but not built: the render refuses it, naming the
# workload, rather than accept a setting nothing would honour.
_render_workload_skew = lambda w: any -> any {
    _s = w.skew
    _env = option("env") or ""
    _where = " in env '${_env}'" if _env else ""
    _pin = [f for f in ["pin_window", "pin_max_replicas"] if f in _s and _s[f] != None and _s[f] != Undefined]
    assert not _pin, \
        "workload '${w.name}'${_where}: skew.${', skew.'.join(_pin)}: pinning a session to the release it loaded is not available yet — nothing would keep the previous release serving it. Remove ${' and '.join(_pin)}; the release handshake (skew.min_client_release here, forge.FrontendSkew on the frontend) works without it"
    assert w.kind == "service", \
        "workload '${w.name}'${_where}: skew is for a service — the workload browsers call. A ${w.kind} answers no client requests, so it has no client release to check. Drop skew from it"
    {"min_client_release": _s.min_client_release or None}
}

# `before` names a workload the env declares, on the same runtime set that
# orders it (a Go renderer / host runner orders within the env).
_check_before = lambda workloads: [any] -> bool {
    _names = [w.name for w in workloads]
    _dangling = ["${w.name} -> ${b}" for w in workloads for b in (w.before or []) if b != BEFORE_ALL and b not in _names]
    assert len(_dangling) == 0, \
        "Workload.before names a workload this environment does not declare: " + ", ".join(_dangling) \
        + ". Declared workloads: " + ", ".join(_names) + "."
    True
}

# `requires` names a workload the env declares: a typo would leave a workload
# that is meant to be skipped with its optional dependency running anyway.
_check_requires = lambda workloads: [any] -> bool {
    _names = [w.name for w in workloads]
    _dangling = ["${w.name} -> ${r}" for w in workloads for r in (w.requires or []) if r not in _names]
    assert len(_dangling) == 0, \
        "Workload.requires names a workload this environment does not declare: " + ", ".join(_dangling) \
        + ". Declared workloads: " + ", ".join(_names) + "."
    True
}

# `config_secrets` names the credentials a workload reads, and nothing renders
# FROM it: forge's generated config projection (config_gen's
# `<x>ConfigEnvMap(cfg, config_secrets)` / `workloadEnvMap`) is what turns each
# name into an env value. A name the final env does not carry is a credential
# the process never receives — and an app with a hard-coded fallback then runs
# on that fallback in production, silently (report d864fe2c: a Node app's
# JWT_SECRET). Refused at render, naming the line that delivers it. A family
# pattern (`APP_OAUTH_<KEY>_CLIENT_SECRET`) projects zero or more names, so it
# is not judged here.
_config_secrets_undelivered = lambda workloads: [any] -> [str] {
    ["${w.name}: ${n}" for w in workloads for n in (w.config_secrets or []) if "<" not in n and n not in (w.env or {})]
}

_check_config_secrets = lambda workloads: [any] -> bool {
    _missing = _config_secrets_undelivered(workloads)
    assert len(_missing) == 0, \
        "Workload.config_secrets names a credential its env never delivers (" + ", ".join(_missing) + "): " \
        + "config_secrets only SELECTS which sensitive fields forge's generated config projection puts in env, " \
        + "so without one the process starts without the value and falls back to whatever default it has. " \
        + "Deliver each in the workload's env from the env's secret store, e.g. " \
        + "`env.JWT_SECRET = forge.ManagedSecret {name = \"JWT_SECRET\"}` (set it with `forge secret set --env <env> JWT_SECRET`), " \
        + "or, in a forge Go project, project the env with `config_gen.<x>ConfigEnvMap(cfg, w.config_secrets) | w.env`; " \
        + "or drop the name from config_secrets if the workload does not read it."
    True
}

# ShellBuild.built_images names a workload forge can build an image for in
# THIS environment: another ShellBuild workload that declares an image. The
# build resolves the edge to the digest that workload pushed, so an edge to a
# workload the env does not declare, to one built some other way, or to
# itself is refused here — at render, naming the edge — rather than at the
# build, after other images have already been pushed.
_check_built_images = lambda workloads: [any] -> bool {
    _builders = [w.name for w in workloads if w.build and w.build.type == "shell" and w.image]
    _edges = [[w.name, v, b] for w in workloads if w.build and w.build.type == "shell" for v, b in w.build.built_images]
    _bad = ["${e[0]}.${e[1]} -> ${e[2]}" for e in _edges if e[2] == e[0] or e[2] not in _builders]
    assert len(_bad) == 0, \
        "ShellBuild.built_images must name ANOTHER workload in this environment that is built by a ShellBuild and declares an image (forge passes it the digest that build pushed): " \
        + ", ".join(_bad) + ". ShellBuild workloads with an image: " + (", ".join(_builders) or "none") + "."
    True
}

# ---------------------------------------------------------------------------
# The RUNTIME MASK (ADR 0002 §3; P2 map §6.2).
#
# What each runtime can honour. `hosted` is GENERATED from Go's
# v1alpha1.FieldProfiles / KindProfiles (tiers/profiles_gen.k), so the
# default-deny table that gates the control plane also gates the author, and
# a field added to the spec is refused on hosted until Go classifies it.
# The Go gate (Workload.Validate(Restricted), server-side) stays the real
# one; this is the same answer at the line that caused it.
#
# host / compose / build-only are forge's own: each field they refuse would
# otherwise be silently ignored by the runtime.
# ---------------------------------------------------------------------------

# Spec fields a runtime that runs a local process or a compose service
# cannot honour, and why.
_LOCAL_REFUSED: {str:str} = {
    "storageGiB": "a local process has no volume to provision; use a host path in its config"
    "namespacedRBAC": "a local process has no Kubernetes identity to grant it to"
    "clusterRBAC": "a local process has no Kubernetes identity to grant it to"
    "configRead": "a local process has no Kubernetes identity to scope"
    "serviceAccount": "a local process has no Kubernetes identity"
    "serviceAccountAnnotations": "a local process has no Kubernetes identity to annotate"
    "sidecars": "a local process has no pod to add a container to"
    "volumes": "a local process has no pod to mount into; it reads the host filesystem"
    "nodeSelector": "a local process is not scheduled onto nodes"
    "tolerations": "a local process is not scheduled onto nodes"
    "podAnnotations": "a local process has no pod to annotate"
    "priorityClassName": "a local process is not scheduled, so there is no pod to rank"
    "enableServiceLinks": "a local process has no pod, so Kubernetes injects no service links"
    "strategy": "a local process has no Deployment to roll out; forge env up starts it once"
    "securityContext": "a local process runs as the user who started it"
    "terminationGracePeriodSeconds": "a local process is stopped by forge env down, not by a kubelet"
}

_COMPOSE_REFUSED: {str:str} = _LOCAL_REFUSED | {
    "preStopSeconds": "the compose file owns how its service stops; set stop_grace_period there"
    "build": "compose builds its own image from the compose file; drop `build`, or bind a runtime forge builds for"
    "ports": "the compose file owns the published ports; declare them there"
    "probes": "the compose file owns the healthcheck; declare it there"
    "replicas": "the compose file owns the scale"
    "autoscale": "the compose file owns the scale; compose runs no autoscaler"
    "command": "the compose file owns the container's command"
    "args": "the compose file owns the container's command"
    "resources": "the compose file owns the container's resources"
    "schedule": "compose has no cron"
    "crds": "compose has no Kubernetes API"
}

_BUILD_ONLY_REFUSED: {str:str} = {
    "ports": "a build-only workload is never run, so nothing listens"
    "probes": "a build-only workload is never run, so there is nothing to probe"
    "replicas": "a build-only workload is never run"
    "autoscale": "a build-only workload is never run, so there is nothing to scale"
    "storageGiB": "a build-only workload is never run"
}

_set = lambda w: any, f: str -> bool {
    _v = w[f]
    bool(_v) if f != "replicas" else _v != 1
}

# A hosted workload's ports may not declare custom `domains`.
#
# The name is not spec. Bringing your own hostname takes an action at YOUR
# registrar, ownership verification and a certificate — asynchronous and
# human-gated, none of which a deploy converges; it binds to ONE environment
# while a single workloads.k renders to many; and the platform may allocate a
# hostname itself, which a spec field would then contradict. So the domain
# lives in the control plane as its own resource, created once and bound per
# env.
#
# Refused HERE, in the render, rather than at deploy: `forge env render` and
# `forge env deploy --plan` have to fail too, or the declaration survives
# review and only fails against a live control plane.
#
# OnCluster is untouched — there you own the ingress, and forge's own
# Gateway/HTTPRoute serves `domains[0]` (kcl/lib/workload_url.k).
_hosted_domain_violations = lambda w: any -> [str] {
    _d = [d for p in (w.ports or []) for d in (p.domains or [])]
    ["domains ${_d}: a hosted custom hostname is a control-plane resource, not spec — it needs DNS at your registrar, ownership verification and a certificate, and it binds to ONE environment while this file renders to many. Create it once and bind it: `forge domain add ${_d[0]}`, then `forge domain bind ${_d[0]} --env <env> --target ${w.name}`. (forge.OnCluster keeps `Port.domains`: there you own the ingress.)"] if _d else []
}

# A port's `allowedSourceCIDRs` is a promise that other clients are turned
# away, so a runtime that cannot keep it must refuse it: serving everyone while
# the declaration reads "restricted" is the failure this prevents. Only hosted
# enforces it (the platform proxy checks the client address and answers 403).
# A host process or a compose service has no ingress forge controls. On a
# cluster you operate, forge renders the Gateway and HTTPRoute but sets no
# client-address detection (ClientTrafficPolicy), so what Envoy sees behind
# your load balancer is not something forge can vouch for. A compose or
# build-only workload already refuses `ports` whole.
_source_cidr_violations = lambda w: any, rt: any -> [str] {
    [
        "port ${p.name}: allowedSourceCIDRs ${p.allowedSourceCIDRs} cannot be enforced on the ${rt.type} runtime, and forge will not drop it silently (the port would serve every client). Only forge.OnHosted enforces a per-port source allowlist; bind this workload to forge.OnHosted, or remove allowedSourceCIDRs and restrict access where you own the ingress."
        for p in (w.ports or []) if p.allowedSourceCIDRs
    ] if rt.type in ["host", "cluster", "external"] else []
}

# A hosted sidecar is classified like the main container (FieldProfiles
# "sidecars.*"): an env channel that is Full-only there is Full-only in a
# sidecar too. On a job or a cron it must be native, or the run never
# completes (v1alpha1 restrictedSidecarErrors, the server-side gate).
_SIDECAR_ENV_PREFIX = "sidecars.env."
_hosted_sidecar_violations = lambda w: any -> [str] {
    ["sidecar ${s.name} env ${e.name} (${f[len(_SIDECAR_ENV_PREFIX):]}): ${tiers.RESTRICTED_FIELD_REASONS[f]}" \
        for s in (w.sidecars or []) for e in (s.env or []) for f in tiers.RESTRICTED_FIELD_REASONS \
        if f.startswith(_SIDECAR_ENV_PREFIX) and tiers.RESTRICTED_FIELD_REASONS[f] and e[f[len(_SIDECAR_ENV_PREFIX):]]] \
    + ["sidecar ${s.name}: a ${w.kind}'s pod finishes only when every container exits, and a plain sidecar runs until it is killed, so the run would never complete: set native = True" \
        for s in (w.sidecars or []) if w.kind in ["job", "cron"] and not s.native]
}

# A hosted workload may mount an emptyDir of its own, size-limited
# (v1alpha1 restrictedVolumeErrors); every other source reads a namespace
# object and is refused with the reason admission gives.
_hosted_volume_violations = lambda w: any -> [str] {
    ["volumes[${v.name}] (secret): ${tiers.RESTRICTED_FIELD_REASONS['volumes.source.secret']}" for v in (w.volumes or []) if v.source and v.source.secret] \
    + ["volumes[${v.name}] (configMap): ${tiers.RESTRICTED_FIELD_REASONS['volumes.source.configMap']}" for v in (w.volumes or []) if v.source and v.source.configMap] \
    + ["volumes[${v.name}] (pvc): ${tiers.RESTRICTED_FIELD_REASONS['volumes.source.pvc']}" for v in (w.volumes or []) if v.source and v.source.pvc] \
    + ["volumes[${v.name}] (kubeconfig): ${tiers.RESTRICTED_FIELD_REASONS['volumes.source.kubeconfig']}" for v in (w.volumes or []) if v.source and v.source.kubeconfig] \
    + ["volumes[${v.name}]: an emptyDir needs sizeLimitBytes on the hosted runtime: hosted scratch space is bounded" \
        for v in (w.volumes or []) if v.source and v.source.emptyDir != None and v.source.emptyDir != Undefined and not v.source.emptyDir.sizeLimitBytes]
}

_mask_violations = lambda w: any, rt: any -> [str] {
    _hosted = ["${f}: ${tiers.RESTRICTED_FIELD_REASONS[f]}" for f in tiers.RESTRICTED_FIELD_REASONS if tiers.RESTRICTED_FIELD_REASONS[f] and f in w and _set(w, f)] \
        + ["env ${k} (${_channel(v)}): ${tiers.RESTRICTED_FIELD_REASONS['env.' + _channel(v)]}" for k, v in w.env if "env." + _channel(v) in tiers.RESTRICTED_FIELD_REASONS and not (_channel(v) == "secretRef" and v.store_key)] \
        + _hosted_sidecar_violations(w) \
        + _hosted_volume_violations(w) \
        + (["kind '${w.kind}' (${tiers.RESTRICTED_KIND_REASONS[w.kind]})"] if w.kind in tiers.RESTRICTED_KIND_REASONS and tiers.RESTRICTED_KIND_REASONS[w.kind] else []) \
        + (["image: a hosted workload needs a build or an image to run"] if not w.build and not w.image else []) \
        + _hosted_domain_violations(w) \
        + (["keep_asset_releases: it is a hosted FRONTEND's asset retention (how many releases' hashed assets the site serves); a workload serves no static assets. Drop it from this binding"] \
            if rt.keep_asset_releases != None and rt.keep_asset_releases != Undefined else []) \
        if rt.type == "hosted" else []
    _host = ["${f}: ${_LOCAL_REFUSED[f]}" for f in _LOCAL_REFUSED if _set(w, f)] \
        + (["replicas: a host workload is one local process; forge env up launches it once"] if w.replicas != 1 else []) \
        + (["autoscale: a host workload is one local process; forge env up launches it once, and nothing scales it"] if w.autoscale else []) \
        + (["build: the ${rt.runner} runner derives its command from a forge.GoBuild; add `build = forge.GoBuild {cmd = ...}`, or set `command` to run a binary verbatim"] \
            if rt.runner in ["go-run", "binary", "delve"] and not (w.build and w.build.type == "go") and not w.command else []) \
        + (["kind '${w.kind}': a local process cannot ${'run on a schedule' if w.kind == 'cron' else 'be a controller-runtime manager'}; bind it to forge.OnCluster"] if w.kind in ["cron", "operator"] else []) \
        if rt.type == "host" else []
    _compose = ["${f}: ${_COMPOSE_REFUSED[f]}" for f in _COMPOSE_REFUSED if _set(w, f)] \
        if rt.type == "compose" else []
    _build_only = ["${f}: ${_BUILD_ONLY_REFUSED[f]}" for f in _BUILD_ONLY_REFUSED if _set(w, f)] \
        + (["build: a build-only workload with no build has nothing to produce"] if not w.build else []) \
        if rt.type == "build-only" else []
    _hosted + _host + _compose + _build_only + _source_cidr_violations(w, rt)
}

# ---------------------------------------------------------------------------
# The applyable stream.
# ---------------------------------------------------------------------------

# One forge.dev/v1alpha1 Workload record: what pkg/deploy.RenderWorkloads
# expands (grouped by forge.dev/cluster + namespace), and the same spec the
# hosted path publishes. The spec is THE SAME VALUE as the entity's.
#
# `release` (Bundle.release, i.e. the release being built or deployed) rides on
# the record as `app.kubernetes.io/version`; the Go expander reads it back and
# stamps it on the pod templates (pkg/deploy stampVersion), so a node agent
# that file-scrapes logs can report service.version. Empty emits no label.
_workload_record = lambda entity: any, part_of: str, release: str = "" -> any {
    {
        apiVersion = "forge.dev/v1alpha1"
        kind = "Workload"
        metadata = {
            name = entity.name
            namespace = entity.runtime.namespace
            labels = labels_lib.managed_labels(entity.name, part_of) | {"forge.dev/cluster" = entity.runtime.cluster} \
                | ({"forge.dev/delivery-unit" = entity.delivery_unit} if entity.delivery_unit else {}) \
                | ({"app.kubernetes.io/version" = release} if release else {})
        }
        spec = entity.spec
    }
}

# One forge.Manifests group, placed and (when named) owned. Every object is
# stamped with the group's RESOLVED cluster (its own, else the primary's),
# including on the primary: the deploy router replicates an object with no
# forge.dev/cluster to EVERY cluster of a multi-cluster env (it never guesses
# a primary for an unattributed object), so leaving the primary's objects
# unstamped put a primary-only ClusterIssuer on every cluster. Only an env
# with no cluster at all leaves the label off.
# THE OWNER OF A forge.Manifests GROUP'S OBJECTS: its name, or none. The ONE
# definition both sides read: _raw_manifests stamps it on every object as
# forge.dev/workload, and output.manifest_owners declares it (the release's
# placement inventory, internal/cli placementDeclarations). A group whose objects
# carry an owner the inventory does not declare is refused when a mixed bundle
# is sealed ("undeclared placement owner"), so the two must never be decided
# apart (a group used to be declared only when it had release_inputs).
_manifests_owner = lambda g: any -> str {
    g.name if g.name else ""
}

_raw_manifests = lambda g: any, primary: any, part_of: str, release: str = "" -> [any] {
    _cluster = g.cluster if g.cluster else (primary.cluster if primary else "")
    _ns = g.namespace if g.namespace else (primary.namespace if primary else "")
    _owner = _manifests_owner(g)
    _stamped = [_stamp_release(m, release, _release_input_digests(g)) for m in g.objects] if g.stamp_release else g.objects
    [_stamp_unit(_stamp_cluster(_default_namespace(_stamp_owner(m, _owner, part_of) if _owner else m, _ns), _cluster) \
        if _cluster else _default_namespace(_stamp_owner(m, _owner, part_of) if _owner else m, _ns), g.delivery_unit) \
        for m in _stamped]
}

# The digests of a forge.Manifests group's release_inputs, by slot: each
# slot's ref as the release snapshot binds it (workload_image_digests, the
# pins workload_image_ref_for reads), else as declared, kept only when it
# ends in `@sha256:<hex>` (`repo@sha256:…`, `oci://repo@sha256:…`). A ref
# with no digest is left out, never guessed from a tag.
_release_input_digests = lambda g: any -> {str: str} {
    _pins = workload_image_digests()
    _slots = _pins[g.name] if g.name and g.name in _pins else {}
    _refs = {k: (_slots[k] if k in _slots else v) for k, v in g.release_inputs}
    {k: "sha256:" + r.split("@sha256:")[-1] for k, r in _refs if regex.match(r, r"^.+@sha256:[a-f0-9]{64}$")}
}

# Release-stamp one raw object (Manifests.stamp_release): the release as the
# app.kubernetes.io/version label (as _workload_record carries it; only when
# it is a valid label value) and the forge.dev/release annotation, and its
# input digests as the forge.dev/release-inputs annotation (a digest is not a
# valid label value). A key the author set on the object wins, like every
# other stamp here. Nothing is stamped where nothing is known.
_stamp_release = lambda manifest: any, release: str, digests: {str: str} -> any {
    _meta = manifest.metadata if manifest.metadata else {}
    _labels = _meta.labels if _meta.labels else {}
    _ann = _meta.annotations if _meta.annotations else {}
    _add_labels = {"app.kubernetes.io/version" = release} \
        if release and regex.match(release, r"^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$") else {}
    _add_ann = ({"forge.dev/release" = release} if release else {}) \
        | ({"forge.dev/release-inputs" = json.encode(digests, sort_keys=True)} if digests else {})
    _new_labels = {k: v for k, v in _add_labels if k not in _labels}
    _new_ann = {k: v for k, v in _add_ann if k not in _ann}
    manifest if not _new_labels and not _new_ann else manifest | {metadata = _meta \
        | ({labels = _labels | _new_labels} if _new_labels else {}) \
        | ({annotations = _ann | _new_ann} if _new_ann else {})}
}

# Place an object in a delivery unit (forge.DeliveryUnit). A label the author
# set on the object itself wins, like every other stamp here.
_stamp_unit = lambda manifest: any, unit: any -> any {
    _meta = manifest.metadata if manifest.metadata else {}
    _labels = _meta.labels if _meta.labels else {}
    manifest if not unit or _labels["forge.dev/delivery-unit"] else manifest | {metadata = _meta | {labels = _labels | {"forge.dev/delivery-unit" = unit}}}
}

# Cluster-scoped kinds a namespace must never be written onto.
_CLUSTER_SCOPED: [str] = [
    "Namespace", "CustomResourceDefinition", "ClusterRole", "ClusterRoleBinding",
    "ClusterIssuer", "StorageClass", "PriorityClass", "RuntimeClass",
    "MutatingWebhookConfiguration", "ValidatingWebhookConfiguration", "APIService",
    "PersistentVolume", "GatewayClass", "IngressClass", "CSIDriver", "Node",
    # Kueue and Kubeflow Trainer (forge.MLStack queue / training add-ons).
    "ClusterQueue", "ResourceFlavor", "Cohort", "WorkloadPriorityClass", "AdmissionCheck",
    "Topology", "ClusterTrainingRuntime",
]

_default_namespace = lambda m: any, ns: str -> any {
    _meta = m.metadata if m.metadata else {}
    m if not ns or _meta.namespace or m.kind in _CLUSTER_SCOPED else m | {metadata = _meta | {namespace = ns}}
}

_stamp_owner = lambda manifest: any, name: str, part_of: str -> any {
    _meta = manifest.metadata if manifest.metadata else {}
    manifest | {metadata = _meta | {labels = labels_lib.owner_labels(_meta.labels if _meta.labels else {}, name, part_of)}}
}

# The Bundle's Gateways as they are RENDERED: as declared, plus the HTTPS
# listener forge adds for OpenBao.public (its host, and a certificate of its
# own). One definition, read by the Gateway, its Certificate and the render
# output, so none of them disagrees about which listeners exist.
_gateways_rendered = lambda b: Bundle -> [any] {
    _plan = _openbao(b).public_plan if b.openbao and b.openbao.public else None
    [g | {listeners = g.listeners + [_public_listener(b.openbao, _plan)]} if (_plan and _plan.add and g.name == b.openbao.public.gateway) else g for g in b.gateways]
}

_public_listener = lambda ob: any, plan: any -> any {
    GatewayListener {
        name = plan.name
        port = 443
        protocol = "HTTPS"
        hostname = ob.public.host
        if plan.tls:
            tls = GatewayTLS {
                cert_issuer = plan.tls.cert_issuer
                secret_name = plan.tls.secret_name
                mode = plan.tls.mode
            }
    }
}

# The Bundle's ingress: Gateways, their Certificates, and the routes on them.
# All of it is rendered into the PRIMARY namespace.
_ingress = lambda b: Bundle, ns: str -> [any] {
    [item for g in _gateways_rendered(b) for item in gw_lib.render_gateway(g, ns)] \
        + [item for g in _gateways_rendered(b) for item in gw_lib.render_certificate(g, ns)] \
        + [item for r in b.http_routes for item in gw_lib.render_http_route(r, b.gateways, ns, b)] \
        + [item for r in b.grpc_routes for item in gw_lib.render_grpc_route(r, b.gateways, ns, b)]
}

# An object with no cluster of its own lands on the PRIMARY target — the same
# rule _raw_manifests applies, for the same reason: the deploy router
# replicates an unattributed object to EVERY cluster of a multi-cluster env.
# Ingress is never env-wide: a Gateway claims one load balancer (often a
# reserved static IP), its Certificate is one ACME order, and a route's
# backend is a Service on one cluster. Unstamped, a Manifests-only secondary
# cluster received a second Gateway on prod's IP and duplicate certificates.
#
# Bundle.config_maps goes through here too. A ConfigMap defaults to the
# primary NAMESPACE, which a secondary cluster need not have, so replicating
# it was an apply failure there, not merely a stray copy (control-plane's
# registry-config, replicated to its daemon cluster). A label the author set
# is kept, which is how one is placed on another cluster.
_place_on_primary = lambda manifest: any, primary: any -> any {
    _meta = manifest.metadata if manifest.metadata else {}
    _labels = _meta.labels if _meta.labels else {}
    manifest if not primary or _labels["forge.dev/cluster"] else _stamp_cluster(manifest, primary.cluster)
}

_stamp_cluster = lambda manifest: any, context: str -> any {
    _meta = manifest.metadata if manifest.metadata else {}
    _labels = _meta.labels if _meta.labels else {}
    manifest | {metadata = _meta | {labels = {k: v for k, v in _labels if k != "forge.dev/cluster"} | {"forge.dev/cluster" = context}}}
}

# The agent's placement and credential planning: every cluster a forge
# workload runs on; an ML stack's cluster with a component scraped through
# its (deprecated) own fields, as in v1.13.0, when forge owns collection (no
# telemetry_collector); and each cluster a forge.NodeAgent targets
# (Observability.node_agents). A telemetry target alone never places the
# agent: the agent makes the cluster a target of the env, and a v1.13.0 env
# that scrapes a cluster it does not deploy to (a local or Flux env, or one
# whose credential delivery has no connected cluster there) must still
# render; _uncollected_telemetry reports it instead.
#
# A NodeAgent's placement comes last, so on a cluster a workload also runs
# on, the {cluster: target} maps built from this list (the agent records,
# the derived credential) take the NodeAgent's target: one agent per
# cluster, and the NodeAgent is the declaration about it.
_obs_workloads = lambda agent_workloads: [any], agent_stacks: [any], agent_obs: any -> [any] {
    _placed = _obs_implicit(agent_workloads, agent_stacks, agent_obs)
    _placed + [{kind = "service", runtime = {type = "cluster", target = a.target}} for a in agent_obs.node_agents] \
        if agent_obs and agent_obs.enabled else _placed
}

# The placements of the implicit agent alone (_obs_workloads without the
# forge.NodeAgents): the forge workloads and the deprecated ML component
# scrapes.
_obs_implicit = lambda agent_workloads: [any], agent_stacks: [any], agent_obs: any -> [any] {
    _scraped = [x.cluster for x in _ml_scrapes(agent_stacks)] \
        if agent_obs and agent_obs.enabled and not agent_obs.telemetry_collector else []
    agent_workloads + [{kind = "service", runtime = {type = "cluster", target = s.cluster}} for s in agent_stacks if s.cluster.cluster in _scraped]
}

# The clusters of the forge.NodeAgents that do nothing: forge already runs
# its implicit agent there, and the NodeAgent overrides nothing (image,
# memory_limit_mib and kubernetes_inventory all unset). Only when an agent
# renders at all (observability on with a destination); in declaration
# order. forge env render warns for each (output.noop_node_agents).
_noop_node_agents = lambda b: Bundle -> [str] {
    _implicit = [t.cluster for t in _cluster_targets(_obs_implicit(b.workloads, b.ml_stacks, b.observability))] \
        if _obs_on(b) and b.observability.destination else []
    [a.target.cluster for a in b.observability.node_agents if a.target.cluster in _implicit \
        and not a.image and not a.memory_limit_mib and not a.kubernetes_inventory] if _implicit else []
}

# The forge.NodeAgent that targets a cluster, or None: the per-cluster
# overrides of its agent record.
_node_agent = lambda o: any, cluster: str -> any {
    _m = [a for a in o.node_agents if a.target.cluster == cluster] if o else []
    _m[0] if _m else None
}

# Each cluster telemetry target the project declared that nothing collects:
# forge owns collection with a destination, and forge's node agent runs on no
# cluster of the target's (no forge workload there, and no forge.NodeAgent
# targets it). {service_name, cluster},
# in render order; empty otherwise. A target forge renders on its own (origin
# "default") is not reported: nobody asked for it. forge env render warns for
# each cluster (output.uncollected_telemetry).
_uncollected_telemetry = lambda b: Bundle -> [any] {
    _owned = bool(_obs_on(b) and b.observability.destination and not b.observability.telemetry_collector)
    _agents = [t.cluster for t in _cluster_targets(_obs_workloads(b.workloads, b.ml_stacks, b.observability))] if _owned else []
    [{"service_name": x["service_name"], "cluster": x["cluster"]} for x in _render_telemetry(b) \
        if x["runtime"] == "cluster" and "origin" not in x and x["cluster"] and x["cluster"] not in _agents] if _owned else []
}

# One ObservabilityAgent record per agent cluster (_obs_workloads), when the
# env declares a destination, with the cluster's forge.NodeAgent overrides.
# Go (pkg/deploy.RenderObservabilityAgent) expands it into the DaemonSet and
# the node-local Service.
_obs_agent_records = lambda b: Bundle, part_of: str -> [any] {
    _o = b.observability
    _targets = {t.cluster: t for t in _cluster_targets(_obs_workloads(b.workloads, b.ml_stacks, b.observability))} if _obs_on(b) and b.observability.destination else {}
    [{
        apiVersion = "forge.dev/v1alpha1"
        kind = "ObservabilityAgent"
        metadata = {
            name = OTEL_AGENT_SERVICE
            namespace = _o.agent.namespace
            labels = labels_lib.managed_labels(OTEL_AGENT_SERVICE, part_of) | {"forge.dev/cluster" = t.cluster}
        }
        spec = {
            "endpoint": _o.destination.endpoint
            "protocol": _o.destination.protocol
            "headersSecret": {
                "name": _o.destination.headers_secret.name
                "key": _o.destination.headers_secret.key
            } if _o.destination.headers_secret else None
            "tokenSecret": {
                "name": _obs_token_secret(_o).name
                "key": _obs_token_secret(_o).key
            } if _obs_token_secret(_o) else None
            "signals": {
                "traces": _o.signals.traces
                "metrics": _o.signals.metrics
                "logs": _o.signals.logs
                "profiles": _obs_profiles_on(b)
            }
            "image": _node_agent(_o, t.cluster).image if _node_agent(_o, t.cluster) and _node_agent(_o, t.cluster).image else _o.agent.image
            "memoryLimitMiB": _node_agent(_o, t.cluster).memory_limit_mib if _node_agent(_o, t.cluster) and _node_agent(_o, t.cluster).memory_limit_mib else _o.agent.memory_limit_mib
        } | ({"exports": [_export_record(_o.signals, x) for x in _o.exports]} if _o.exports else {}) | _tel_agent_spec(b, t.cluster) | _k8s_inventory_spec(_agent_inventory(_o, t.cluster), t.cluster, _ml_spare_inventory_objects(b.ml_stacks, t.cluster))
    } for _, t in _targets]
}

# The InventoryObject a cluster's inventory adds when a stack there declares
# a Kueue forge.Spares (kcl/ml.k): the placeholder pods by label, with the
# node each holds, so control-plane's accel-idle can skip them exactly
# (control-plane#4867). A pods object the inventory declares itself wins.
_ml_spare_inventory_objects = lambda stacks: [any], cluster: str -> [any] {
    [InventoryObject {
        resource = "pods"
        label_selector = "${ML_SPARE_LABEL}=true"
        fields = ["spec.nodeName"]
        labels = [ML_SPARE_LABEL]
    }] if len([s for s in stacks or [] if s.cluster.cluster == cluster and len([sp for sp in s.spares if sp.queue]) > 0]) > 0 else []
}

# The KubernetesInventory that applies on a cluster: its forge.NodeAgent's,
# else the env-wide Observability.agent one. Undefined when neither declares
# one.
_agent_inventory = lambda o: any, cluster: str -> any {
    _na = _node_agent(o, cluster)
    _na.kubernetes_inventory if _na and _na.kubernetes_inventory else o.agent.kubernetes_inventory
}

# The `kubernetesInventory` of every agent record (_obs_agent_records).
_k8s_inventory_records = lambda b: Bundle -> [any] {
    [r.spec.kubernetesInventory for r in _obs_agent_records(b, "") if "kubernetesInventory" in r.spec]
}

# A declared InventoryList as the agent record carries it
# (pkg/deploy.InventoryList), its nested lists included: three levels, the
# most kcl/schema.k lets lists nest.
_inventory_list_leaf = lambda l: InventoryList -> {str:} {
    {"path": l.path, "fields": l.fields, "max": l.max}
}
_inventory_list_mid = lambda l: InventoryList -> {str:} {
    _inventory_list_leaf(l) | ({"lists": [_inventory_list_leaf(n) for n in l.lists]} if l.lists else {})
}
_inventory_list_record = lambda l: InventoryList -> {str:} {
    _inventory_list_leaf(l) | ({"lists": [_inventory_list_mid(n) for n in l.lists]} if l.lists else {})
}

# The `kubernetesInventory` key of a cluster's agent record (kcl/schema.k
# KubernetesInventory; pkg/deploy.KubernetesInventory): absent unless the
# inventory that applies there is declared and enabled.
_k8s_inventory_spec = lambda inventory: any, cluster: str, extra: [any] -> {str:} {
    _k = inventory
    _objects = (_k.objects + [x for x in extra if x.resource not in [o.resource for o in _k.objects]]) if _k else []
    {"kubernetesInventory": {
        "cluster": cluster
        "nodeInterval": _k.node_interval
        "workloadInterval": _k.workload_interval
        "events": _k.events
        if _objects:
            "objects": [{
                "group": o.group
                "resource": o.resource
                "mode": o.mode
                if o.mode == "pull":
                    "interval": o.interval
                if o.namespaces:
                    "namespaces": o.namespaces
                if o.label_selector:
                    "labelSelector": o.label_selector
                if o.fields:
                    "fields": o.fields
                if o.labels:
                    "labels": o.labels
                if o.lists:
                    "lists": [_inventory_list_record(l) for l in o.lists]
            } for o in _objects]
        if _k.node_labels:
            "nodeLabels": _k.node_labels
    }} if _k and _k.enabled else {}
}

# ---------------------------------------------------------------------------
# Declared telemetry on forge's node agent (pkg/deploy/observability_telemetry.go).
# The agent record of a cluster carries that cluster's Telemetry targets (the
# `output.telemetry` entries, unnormalized: Go normalizes), and Go renders
# them through pkg/telemetry/collector into the agent's own config. Only when
# the env names no collector of its own: Observability.telemetry_collector
# is "the collector that scrapes this env's Telemetry, when it is not forge's
# agent", so declaring it moves every target off the agent (one collector per
# target, never two).
# ---------------------------------------------------------------------------

_tel_agent_targets = lambda b: Bundle, cluster: str -> [any] {
    [x for x in _render_telemetry(b) if x["runtime"] == "cluster" and x["cluster"] == cluster] \
        if b.observability and not b.observability.telemetry_collector else []
}

# The `telemetry` key of the agent record's spec: absent when the cluster has
# no targets, so an env without Telemetry renders the record as before.
_tel_agent_spec = lambda b: Bundle, cluster: str -> {str:} {
    {"telemetry": _tel_agent_targets(b, cluster)} if _tel_agent_targets(b, cluster) else {}
}

# Every credential (a bearer token, a CA) a target on forge's node agent
# reads: {cluster, service, ref}, ref as _tel_secret renders it.
_tel_agent_secret_refs = lambda b: Bundle -> [any] {
    _clusters = {t.cluster: t for t in _cluster_targets(_obs_workloads(b.workloads, b.ml_stacks, b.observability))} if _obs_on(b) and b.observability.destination else {}
    [{"service": x["service_name"], "ref": r} for c, _ in _clusters for x in _tel_agent_targets(b, c) \
        for r in [m["bearer_token"] for m in x["metrics"] + x["profiles"]] + [m["tls"]["ca"] for m in x["metrics"] + x["profiles"] if m["tls"]] if r]
}

# The agent mounts each of those Secrets from its own namespace, NOT
# optionally (the collector reads every credentials file when it loads its
# config, so one missing file stops every signal on the node), so each must
# be supplied there, exactly as the destination's own credential must
# (_headers_secret_supplied): a required_secrets entry (checked live by the
# deploy preflight), a rendered_secrets entry, or a control_plane_secrets one.
_check_agent_telemetry = lambda b: Bundle -> bool {
    _refs = _tel_agent_secret_refs(b)
    _ns = b.observability.agent.namespace if _refs else ""
    _delivered = _cps_all(_obs_workloads(b.workloads, b.ml_stacks, b.observability), b.observability, _cps_decl(b.workloads, _idns(b), b.env, b.project, b.control_plane_secrets + _ml_remediation_cps(b.ml_stacks) + _admin_cps(b.workloads, b.admin_actions))) if _refs else []
    _missing = [d for d in _refs if not (any s in b.required_secrets { s.name == d.ref.secret and s.namespace == _ns and d.ref.key in s.keys } \
        or any s in b.rendered_secrets { s.name == d.ref.secret and s.namespace == _ns and d.ref.key in s.keys } \
        or any s in _delivered { s.name == d.ref.secret and _cps_ns(s) == _ns and d.ref.key in CONTROL_PLANE_SECRET_KINDS[s.kind] })]
    _named = sorted({d.service + ": secret " + d.ref.secret + " key " + d.ref.key: 0 for d in _missing})
    assert not _missing, \
        "Telemetry ${_named} is not supplied for forge's node agent in namespace '${_ns}', which mounts it (a missing credential file stops the agent). Declare it so the deploy can check it: `required_secrets = [forge.ExternalSecret {name = \"<secret>\", namespace = \"${_ns}\", keys = [\"<key>\"]}]` for a Secret you provision out of band, or a `rendered_secrets` entry in that namespace"
    True
}

# DeliveryPolicy, every control resolved. The key set is the release shape's
# `delivery_policy`; lists are sorted so the shape does not depend on the order
# the author typed them in.
_render_delivery_policy = lambda p: DeliveryPolicy, hosted: bool -> any {
    _ex = {e.id: {"id": e.id, "reason": e.reason, "expires": e.expires} for e in p.vuln_gate.exemptions if not (e.packages or e.artifacts or e.locations)}
    # A scoped exemption is recorded in a list of its own, which a reader
    # predating scopes never reads as covering the advisory everywhere.
    _scoped = {_vuln_exemption_identity(e): {
        "id": e.id
        "reason": e.reason
        "expires": e.expires
        if e.packages:
            "packages": sorted(e.packages)
        if e.artifacts:
            "artifacts": sorted(e.artifacts)
        if e.locations:
            "locations": sorted(e.locations)
    } for e in p.vuln_gate.exemptions if e.packages or e.artifacts or e.locations}
    _lic = {e.package: {"package": e.package, "reason": e.reason, "expires": e.expires} for e in p.license_gate.exemptions} if p.license_gate else {}
    # Signing.registry_credentials, keyed by registry host (unique: schema.k).
    _rc = {c.registry: {"registry": c.registry, "username": c.username, "secret": c.secret} for c in p.signing.registry_credentials} if p.signing else {}
    # Freeze windows by name (unique: Freeze's check), rendered sorted.
    _fw = {w.name: {
        "name": w.name
        "reason": w.reason
        "timezone": w.timezone
        if w.start:
            "start": w.start
        if w.end:
            "end": w.end
        if w.weekly_start:
            "weekly_start": w.weekly_start
        if w.weekly_end:
            "weekly_end": w.weekly_end
    } for w in p.freeze.windows} if p.freeze else {}
    {
        "trusted_builder": {"mode": p.trusted_builder.mode, "builders": sorted(p.trusted_builder.builders)}
        # Unset signing / flux_verify resolve for where the env delivers:
        # audit with a control plane, off without one (schema.k).
        "signing": {
            "mode": _delivery_signing_mode(p, hosted)
            "key": p.signing.key if p.signing else "org_kms"
            "key_ref": p.signing.key_ref if p.signing and p.signing.key_ref else None
            "public_key": p.signing.public_key if p.signing and p.signing.public_key else None
            "control_plane_verifies": True if p.signing and p.signing.control_plane_verifies else None
            "oidc_issuer": p.signing.oidc_issuer if p.signing and p.signing.oidc_issuer else None
            "oidc_subject": p.signing.oidc_subject if p.signing and p.signing.oidc_subject else None
            # Absent when none are declared, so such a policy renders as it
            # did before the field; sorted by registry host.
            if _rc:
                "registry_credentials": [_rc[r] for r in sorted(_rc)]
        }
        "provenance_sbom": {"mode": p.provenance_sbom.mode}
        "flux_verify": {"mode": _delivery_flux_verify_mode(p, hosted)}
        "admission_verify": {"mode": p.admission_verify.mode}
        "signed_promotions": {"mode": p.signed_promotions.mode}
        "vuln_gate": {
            "mode": _delivery_vuln_gate_mode(p)
            "block_severity": p.vuln_gate.block_severity
            "warn_severity": p.vuln_gate.warn_severity
            "block_kev": p.vuln_gate.block_kev
            "fixable_only": p.vuln_gate.fixable_only
            "exemptions": [_ex[i] for i in sorted(_ex)]
            if _scoped:
                "scoped_exemptions": [_scoped[i] for i in sorted(_scoped)]
        }
        "bundle_kinds": {"mode": p.bundle_kinds.mode, "allow": sorted(p.bundle_kinds.allow), "deny": sorted(p.bundle_kinds.deny)}
        # The approvals rules beyond required / approvers are rendered only
        # when they differ from the default, so a policy that declares none
        # renders (and hashes) as it did before them.
        "approvals": _render_approvals(p.approvals)
        if p.health_gate:
            "health_gate": {
                "mode": p.health_gate.mode
                "after": sorted(p.health_gate.after)
                if p.health_gate.min_soak:
                    "min_soak": p.health_gate.min_soak
                if p.health_gate.require != "healthy":
                    "require": p.health_gate.require
            }
        # Every field spelled out: the control is a key of its own
        # (release.BundleFeatureErrorBudget), so nothing older reads it.
        if p.error_budget:
            "error_budget": {
                "mode": p.error_budget.mode
                "slos": sorted(p.error_budget.slos)
                "min_remaining": p.error_budget.min_remaining
                "block_on": sorted(p.error_budget.block_on)
                "freeze": p.error_budget.freeze
                "floor": p.error_budget.floor
                "on_thin": p.error_budget.on_thin
            }
        if p.freeze:
            "freeze": {
                "mode": p.freeze.mode
                "windows": [_fw[n] for n in sorted(_fw)]
                "allow_rollback": p.freeze.allow_rollback
                "override": p.freeze.override
            }
        if p.required_gates:
            "required_gates": {"mode": p.required_gates.mode, "names": sorted(p.required_gates.names)}
        if p.approval_hook:
            "approval_hook": {
                "mode": p.approval_hook.mode
                "url": p.approval_hook.url if p.approval_hook.url else None
                "argv": p.approval_hook.argv if p.approval_hook.argv else None
                "timeout_seconds": p.approval_hook.timeout_seconds
            }
        if p.license_gate:
            "license_gate": {
                "mode": p.license_gate.mode
                "allow": sorted(p.license_gate.allow)
                "deny": sorted(p.license_gate.deny)
                "exemptions": [_lic[k] for k in sorted(_lic)]
            }
        # DORA's definitions (kcl/dora.k), sets rendered sorted. A policy at
        # its defaults is dropped by the shape's canonical form, so it hashes
        # as one that declares none.
        if p.dora:
            "dora": {
                "count_as_failure": sorted(p.dora.count_as_failure)
                "failure_window": p.dora.failure_window
                "restore_sources": sorted(p.dora.restore_sources)
                "exclude_from_dora": p.dora.exclude_from_dora
            }
    }
}

# ReleaseHealth, resolved. The key set is the release shape's
# `release_health`; the window is in seconds and fail_on is sorted, without
# the findings warn_on demotes (the shape records only the failing set, so
# every reader, of any age, judges by it).
# require_baseline is present only when it is not the default ("any"), and
# regressed_issue_min_events only when it is set and differs from
# new_issue_min_events (which it follows unset), and error_rate_min_errors
# and baseline_window_seconds only when they are not the defaults (10, 24h),
# and alert_baseline_min_firings only when it is not the default (1), and
# seo_max_score_drop and a11y_max_score_drop only when they are not the
# default (10), and services only for the services that skip something (each
# skip list sorted), so a render that keeps them records none of them.
# quiet is always written: a shape without it is one recorded before it.
_render_release_health = lambda h: ReleaseHealth -> any {
    _skips = {name: {"skip": sorted(s.skip)} for name, s in h.services if s.skip}
    {
        "window_seconds": _release_health_seconds(h.window)
        "min_requests": h.min_requests
        "max_error_rate_increase": h.max_error_rate_increase
        "max_p95_ratio": h.max_p95_ratio
        "new_issue_min_events": h.new_issue_min_events
        "fail_on": sorted([c for c in h.fail_on if c not in h.warn_on])
        "quiet": h.quiet
        if h.require_baseline != "any":
            "require_baseline": h.require_baseline
        if h.regressed_issue_min_events and h.regressed_issue_min_events != h.new_issue_min_events:
            "regressed_issue_min_events": h.regressed_issue_min_events
        if h.error_rate_min_errors != 10:
            "error_rate_min_errors": h.error_rate_min_errors
        if _release_health_seconds(h.baseline_window) != 86400:
            "baseline_window_seconds": _release_health_seconds(h.baseline_window)
        if h.alert_baseline_min_firings != 1:
            "alert_baseline_min_firings": h.alert_baseline_min_firings
        if h.seo_max_score_drop != 10:
            "seo_max_score_drop": h.seo_max_score_drop
        if h.a11y_max_score_drop != 10:
            "a11y_max_score_drop": h.a11y_max_score_drop
        if _skips:
            "services": _skips
    }
}

# ---------------------------------------------------------------------------
# Uptime checks (schema.k Uptime): the declared checks plus the ones forge
# derives for a hosted env, resolved to the release shape's `uptime_checks`.
# ---------------------------------------------------------------------------

# A hosted env: one the control plane runs and can probe from outside. A
# local or ephemeral env, and one with no control plane, derives nothing.
_uptime_derives = lambda b: Bundle -> bool {
    bool(b.control_plane) and b.lifecycle not in ["local", "ephemeral"] and (not b.uptime or b.uptime.defaults)
}

# The route-<name> check name a route's derived check takes.
_uptime_route_name = lambda r: any -> str {
    "route-" + r.name
}

# A derived check's common fields. Written out in full, like a declared check,
# so the shape is the whole truth.
_uptime_default = lambda name: str -> any {
    {
        "name": name
        "method": "GET"
        "interval_seconds": 60
        "timeout_seconds": 10
        "source": "default"
    }
}

# Up at any answer below 500: what a derived check expects of an address whose
# own path may legitimately 404 or ask for a login.
_uptime_below_500 = ["2xx", "3xx", "4xx"]

# A hosted workload that exposes a port: the only workload with a public
# hostname.
_uptime_exposes = lambda w: any -> bool {
    bool(w.runtime and w.runtime.type == "hosted" and [p for p in (w.ports or []) if p.expose])
}

# A URL whose host is a wildcard (`https://*.example.com`): it names a set of
# hosts, none of which resolves, so a prober can never reach it.
_uptime_wildcard = lambda u: str -> bool {
    "*" in (u.split("://")[-1].split("/")[0] if u else "")
}

# The routes whose public URL is a wildcard host: never derived (a check of
# one could only ever report down), but still names `Uptime.skip` may hold,
# since earlier forges derived them.
_uptime_wildcard_routes = lambda b: Bundle -> [str] {
    [_uptime_route_name(r) for r in b.http_routes if _uptime_wildcard(wurl_lib.route_public_url(r, b))]
}

# The backend a route check's HTTPRoute sends to, recorded on the check as
# "<namespace>/<service>:<port>" (the routes render into the primary
# namespace; "<service>:<port>" when the env has none). The uptime alert
# defaults raise one alert for the checks of one backend that fail together.
_uptime_backend = lambda r: any, b: Bundle -> str {
    _pt = _primary_target(b)
    (_pt.namespace + "/" if _pt and _pt.namespace else "") + gw_lib.route_backend(r, b)
}

# Every check forge derives, as {name: check}. A hosted frontend or a hosted
# workload with an exposed port is checked at its platform hostname; a route
# is checked at its public URL when some hostname names it, unless that
# hostname is a wildcard. A workload may serve nothing at `/` (an API answers
# 404 there) or ask for a login, so like a route it is up at any answer below
# 500. A frontend's `/` is its site: a 404 there is an outage.
_uptime_derived = lambda b: Bundle -> {str: any} {
    _frontends = [f.name for f in b.frontends if f.runtime and f.runtime.type == "hosted"]
    _workloads = [w.name for w in b.workloads if _uptime_exposes(w)]
    _routes = [r for r in b.http_routes if wurl_lib.route_public_url(r, b) and not _uptime_wildcard(wurl_lib.route_public_url(r, b))]
    ({n: _uptime_default(n) | {"target": n} for n in _frontends} \
        | {n: _uptime_default(n) | {"target": n, "expect_status": _uptime_below_500} for n in _workloads} \
        | {_uptime_route_name(r): _uptime_default(_uptime_route_name(r)) | {
            "url": wurl_lib.route_public_url(r, b)
            "expect_status": _uptime_below_500
            "backend": _uptime_backend(r, b)
        } for r in _routes}) if _uptime_derives(b) else {}
}

# A declared check, resolved: a route becomes its public URL, and every
# default is written out so the shape is the whole truth.
_uptime_declared = lambda c: any, b: Bundle -> any {
    _routes = [r for r in b.http_routes + b.grpc_routes if r.name == c.route]
    assert not c.route or len(_routes) == 1, \
        "UptimeCheck '${c.name}': route '${c.route}' names no HTTPRoute of this Bundle (have: ${[r.name for r in b.http_routes]})"
    _url = wurl_lib.route_public_url(_routes[0], b) if c.route else c.url
    assert not c.route or _url, \
        "UptimeCheck '${c.name}': route '${c.route}' has no public hostname (no route, listener or gateway host): set one, or use `url`"
    assert not _uptime_wildcard(_url), \
        "UptimeCheck '${c.name}': ${_url} has a wildcard host, which no prober can reach: check one concrete hostname with `url`"
    assert not c.target or c.target in _env_names(b.workloads, b.infra, b.frontends), \
        "UptimeCheck '${c.name}': target '${c.target}' is not a workload or frontend of this Bundle"
    assert not c.target or c.target in _hosted_names(b.workloads, [], b.frontends), \
        "UptimeCheck '${c.name}': target '${c.target}' does not run on the hosted runtime, so the platform has no hostname for it: use `url` for an endpoint you operate"
    {
        "name": c.name
        "url": _url if _url else None
        "target": c.target if c.target else None
        "path": c.path if c.path and c.path != "/" else None
        "method": c.method
        "interval_seconds": _uptime_seconds(c.interval)
        "timeout_seconds": _uptime_seconds(c.timeout)
        "expect_status": sorted(c.expect_status) if c.expect_status else None
        "expect_body": c.expect_body if c.expect_body else None
        # Recorded only when off: an absent key arms the alerts, as it did
        # before the field existed.
        "default_alerts": False if not c.default_alerts else None
        # A route check records the backend its route sends to, like a
        # derived one; a url or target check has none.
        "backend": _uptime_backend(_routes[0], b) if c.route else None
        "source": "user"
    }
}

# The env's checks, sorted by name: derived, minus `skip`, replaced by a
# declared check of the same name, plus the declared ones.
_render_uptime_checks = lambda b: Bundle -> [any] {
    _derived = _uptime_derived(b)
    _u = b.uptime
    _skip = _u.skip if _u else []
    assert all n in _skip {n in _derived or n in _uptime_wildcard_routes(b)}, \
        "Uptime.skip names ${[n for n in _skip if n not in _derived]}, which forge does not derive a check for here (derived: ${sorted([n for n in _derived])})"
    _declared = {c.name = _uptime_declared(c, b) for c in (_u.checks if _u else [])}
    _all = {k = v for k, v in _derived if k not in _skip and k not in _declared} | _declared
    [{k = v for k, v in _all[n] if v != None} for n in sorted([n for n in _all])]
}

# ---------------------------------------------------------------------------
# Agent events (schema.k AgentEvents), resolved to the release shape's
# `agent_events` (release.ShapeAgentEvents): every declaration, keyed by the
# scope it attaches to. Only declared scopes appear, and the whole key is
# absent when the env declares none, so an env without renders as before.
# ---------------------------------------------------------------------------

_render_agent_events_rule = lambda a: AgentEvents -> any {
    {
        "enabled": a.enabled
        if a.events:
            "events": sorted(a.events)
        if a.min_severity:
            "min_severity": a.min_severity
    }
}

_render_agent_events = lambda b: Bundle -> any {
    _alerts = b.observability.alerts if b.observability else None
    # A Telemetry's alerts are env rules too (_tel_alert_rules). A disabled
    # rule or default never fires, so what it declares is left out.
    _rules = [r for r in (_alerts.rules if _alerts else []) + [x.rule for x in _tel_alert_rules(b)] if r.enabled and r.agent_events]
    # A database name is unique across the three lists (the Bundle checks it).
    _dbs = [d for d in b.databases + b.external_databases + b.schema_only_databases if d.agent_events]
    _out = {
        "env": _render_agent_events_rule(b.agent_events) if b.agent_events else None
        "workloads": {w.name: _render_agent_events_rule(w.agent_events) for w in b.workloads if w.agent_events}
        "frontends": {f.name: _render_agent_events_rule(f.agent_events) for f in b.frontends if f.agent_events}
        "databases": {d.name: _render_agent_events_rule(d.agent_events) for d in _dbs}
        "alerts": {r.alert: _render_agent_events_rule(r.agent_events) for r in _rules}
        "alert_defaults": {id: _render_agent_events_rule(d.agent_events) for id, d in (_alerts.defaults if _alerts else {}) if d.enabled and d.agent_events}
    }
    {k = v for k, v in _out if v}
}

# ---------------------------------------------------------------------------
# Access protection (workload.k Protection): the gate in front of each hosted
# workload's and frontend's platform URL, resolved to the release shape's
# `protection`. Only a protected binding has an entry: absence is public.
# ---------------------------------------------------------------------------

# The bindings with a platform URL to gate: every hosted frontend, and every
# hosted workload that exposes a port (the set _uptime_derived probes).
_protection_bindings = lambda b: Bundle -> [any] {
    [{"name": f.name, "runtime": f.runtime} for f in b.frontends if f.runtime and f.runtime.type == "hosted"] \
        + [{"name": w.name, "runtime": w.runtime} for w in b.workloads if _uptime_exposes(w)]
}

# One binding's gate, written out in full so the shape is the whole truth.
# None for an explicit `modes = []`, which is public.
_protection_entry = lambda target: str, p: Protection, source: str -> any {
    {k = v for k, v in {
        "target": target
        "modes": sorted(p.modes)
        "password_secret": p.password.name if p.password else None
        "exempt_paths": sorted(p.exempt_paths) if p.exempt_paths else None
        "session_hours": p.session_hours
        "source": source
    } if v != None} if p.modes else None
}

# A binding's resolved gate: what it declares, else, in a preview instance
# (Bundle.preview, bound by `forge env preview create`), the preview default
# forge.Protection {} (org members and bypass tokens). Every other env's
# undeclared binding is public, as before protection existed.
_protection_resolved = lambda x: any, b: Bundle -> any {
    _protection_entry(x.name, x.runtime.protection, "declared") if x.runtime.protection \
        else (_protection_entry(x.name, Protection {}, "preview_default") if b.preview else None)
}

# The env's protected bindings, sorted by target.
_render_protection = lambda b: Bundle -> [any] {
    _portless = [w.name for w in b.workloads if _declares_protection(w.runtime) and not _uptime_exposes(w)]
    assert not _portless, \
        "workload ${_portless} declares forge.OnHosted.protection but exposes no port, so it has no URL to gate: expose a port (ports = [fw.Port {..., expose = True}]) or drop `protection`"
    _by = {x.name = _protection_resolved(x, b) for x in _protection_bindings(b)}
    [_by[n] for n in sorted([n for n in _by]) if _by[n]]
}

# ---------------------------------------------------------------------------
# Status page (schema.k StatusPage), resolved to the release shape's
# `status_page`. Every check a component names must be in the env's final
# check list, the way Uptime.skip refuses a name forge derives no check for.
# ---------------------------------------------------------------------------

_render_status_page = lambda b: Bundle -> any {
    _p = b.status_page
    _checks = [c.name for c in _render_uptime_checks(b)]
    _unknown = ["${c.name}: ${n}" for c in _p.components for n in c.checks if n not in _checks]
    assert not _unknown, \
        "StatusPage.components name uptime checks this env does not have: ${_unknown} (its checks: ${_checks}). A component shows the env's uptime checks: name one of them, declare it in forge.Uptime.checks, or stop skipping it"
    _page = {
        "title": _p.title
        "logo_url": _p.logo_url if _p.logo_url else None
        "accent_color": _p.accent_color if _p.accent_color else None
        # auto is the default: no key, so a page that never chose a theme
        # renders the same shape as before the field existed.
        "theme": _p.theme if _p.theme and _p.theme != "auto" else None
        "links": [{"label": l.label, "url": l.url} for l in _p.links] if _p.links else None
        "components": [{k = v for k, v in {
            "name": c.name
            "description": c.description if c.description else None
            "checks": sorted(c.checks)
        } if v != None} for c in _p.components]
    }
    {k = v for k, v in _page if v != None}
}

# The env's mobile apps, one list: Bundle.client_apps, then the apps declared
# only on Observability.client_apps (deprecated placement, still read). An app
# on both is one app: the checks in Bundle require the two to agree.
_all_client_apps = lambda b: Bundle -> [ClientApp] {
    _top = b.client_apps if b.client_apps else []
    _legacy = b.observability.client_apps if b.observability and b.observability.client_apps else []
    _top + [a for a in _legacy if a.name not in [t.name for t in _top]]
}

_render_client_app = lambda a: ClientApp -> any {
    {
        "name": a.name, "platform": a.platform, "app_id": a.app_id
        if a.attestation and a.attestation.mode != "off":
            "attestation": _render_client_attestation(a)
        "release_health": {
            "crash_free_sessions_min": a.release_health.crash_free_sessions_min
            "crash_free_users_min": a.release_health.crash_free_users_min
            "min_sessions": a.release_health.min_sessions
            "max_drop": a.release_health.max_drop
            "new_crash_issue_min_events": a.release_health.new_crash_issue_min_events
        }
        if a.sign_in:
            "sign_in": True
        if a.redirect_path:
            "redirect_path": a.redirect_path
        if a.universal_link:
            "universal_link": a.universal_link
        if a.frontend:
            "frontend": a.frontend
        if a.apple_team_id:
            "apple_team_id": a.apple_team_id
        if a.android_cert_fingerprints:
            "android_cert_fingerprints": a.android_cert_fingerprints
        if a.associated_site:
            "associated_site": a.associated_site
    }
}

# The declaration, as the Go side (forge env up, the local forwarder) reads it.
# _render_client_attestation is a forge.ClientApp's attestation, defaults
# filled (bundle_id and package_name from the app's app_id).
_render_client_attestation = lambda a: ClientApp -> any {
    _t = a.attestation
    {
        "mode": _t.mode
        if _t.ios:
            "ios": {
                "team_id": _t.ios.team_id
                "bundle_id": _t.ios.bundle_id or a.app_id
                "environment": _t.ios.environment
            }
        if _t.android:
            "android": {
                "package_name": _t.android.package_name or a.app_id
                "cloud_project_number": _t.android.cloud_project_number
                "credential_secret": _t.android.credential_secret
                "certificate_sha256": _t.android.certificate_sha256
                "device_integrity": _t.android.device_integrity
            }
    }
}

_render_observability = lambda b: Bundle -> any {
    _o = b.observability
    _tel_rules = _tel_alert_rules(b)
    {
        "enabled": _o.enabled
        "local_port": _o.local_port
        "dev_telemetry": _o.dev_telemetry
        "local_endpoint": _obs_local_endpoint(b) or None
        "profiles_endpoint": _obs_profiles_local_endpoint(b) or None
        # The local alerting loop (Alertmanager + evaluator): only beside the
        # local ClickStack, which is what the evaluator queries.
        "alertmanager_port": _o.alertmanager_port if _o.enabled and not _o.destination and _o.alertmanager_port > 0 else None
        "alerts_port": _o.alerts_port if _o.enabled and not _o.destination and _o.alerts_port > 0 else None
        "destination": {
            "endpoint": _o.destination.endpoint
            "protocol": _o.destination.protocol
            "headers_secret": {
                "name": _o.destination.headers_secret.name
                "key": _o.destination.headers_secret.key
            } if _o.destination.headers_secret else None
            "token_secret": {
                "name": _obs_token_secret(_o).name
                "key": _obs_token_secret(_o).key
            } if _obs_token_secret(_o) else None
            "token_from_control_plane": _o.destination.token_from_control_plane
        } if _o.destination else None
        # The extra exports, signals resolved: rendered only when declared,
        # so an env without them renders as it did before the field.
        if _o.exports:
            "exports": [_render_export(_o.signals, x) for x in _o.exports]
        # The mobile apps that report into the env (forge.ClientApp): rendered
        # only when declared, so an env without them renders as before. The
        # merged list: Bundle.client_apps and this field's own.
        if _all_client_apps(b):
            "client_apps": [_render_client_app(a) for a in _all_client_apps(b)]
        "signals": {
            "traces": _o.signals.traces
            "metrics": _o.signals.metrics
            "logs": _o.signals.logs
            "profiles": _obs_profiles_on(b)
            "metadata": _o.signals.metadata
            "browser": _o.signals.browser
            # Derived, as policy.opt_in is: the deprecated env-wide switch
            # or any frontend's telemetry.replay.
            "replay": _obs_replay_opted_in(b)
        }
        # The opt-out (and the one opt-in), resolved: recorded in the release shape.
        "policy": {
            "enabled": _o.enabled
            "disabled": _obs_disabled(b)
            "opt_in": ["replay"] if _obs_replay_opted_in(b) else []
        }
        "sampling": {
            "traces_ratio": _o.sampling.traces_ratio
            "errors_always": _o.sampling.errors_always
            "destination_tail_samples": _o.sampling.destination_tail_samples
        }
        "retention": {
            "traces_days": _o.retention.traces_days
            "metrics_days": _o.retention.metrics_days
            "logs_days": _o.retention.logs_days
            "browser_days": _o.retention.browser_days
            "overrides": [{"service": o.service, "signal": o.signal, "days": o.days} for o in _o.retention.overrides]
            "replay_days": _o.retention.replay_days
            "errors_days": _o.retention.errors_days
            "product_events_days": _o.retention.product_events_days
        } | ({"edge_days": _o.retention.edge_days} if _o.retention.edge_days else {})
        # GenAI content capture: rendered only when a switch is on, so an env
        # that captures nothing renders as it did before the field.
        if _o.genai_content.messages == "on" or _o.genai_content.tool_io == "on":
            "genai_content": {
                "messages": _o.genai_content.messages
                "tool_io": _o.genai_content.tool_io
                "sample": _o.genai_content.sample
                "max_attribute_bytes": _o.genai_content.max_attribute_bytes
                "retention_days": _o.genai_content.retention_days
                "redact": _o.genai_content.redact
            }
        "agent": {
            "namespace": _o.agent.namespace
            "image": _o.agent.image
            "memory_limit_mib": _o.agent.memory_limit_mib
        }
        # Alerting is a declaration only: the author's rules (severity
        # defaulted), the tuning of the generated defaults, and the routes. Go
        # resolves the defaults and, absent routes, the in-app + Slack fan-out.
        # A Telemetry's alerts join the env's rules (_tel_alert_rules).
        if _o.alerts.rules or _o.alerts.defaults or _o.alerts.routes or _o.alerts.receivers or _o.alerts.heartbeats or _tel_rules:
            "alerts": _render_alerts(_o.alerts, _tel_rules)
        # The project's Events funnels and counts (forge generate merges every
        # env's into the Product dashboard). Omitted when undeclared.
        if _o.analytics:
            "analytics": _render_project_analytics(_o.analytics)
        # The read source `forge obs check` queries directly (forge.ObservabilityRead):
        # rendered only when declared, so an env without it renders as before.
        if _o.read:
            "read": _render_obs_read(_o.read, b.release_health)
    }
}

# Observability.read, resolved: where each source is and how its series are
# labelled, never a credential value (only the env var that holds it).
# `fail_on_explicit` is the codes the env's release_health.fail_on names
# itself, not by default: a check the source cannot answer holds the verdict
# only when fail_on names it (selfhosted-metrics decision 4). The read's own
# `fail_on_explicit`, when declared, is that list (warn_on still takes codes
# out). Otherwise it is the declared release_health's fail_on: the Bundle
# refuses a read beside a release_health whose fail_on equals the default
# without `fail_on_explicit`, the one case KCL cannot tell apart. No
# release_health names nothing.
_render_obs_read = lambda r: ObservabilityRead, h: any -> any {
    _p = r.prometheus
    {
        if _p:
            "prometheus": {
                "url": _p.url
                if _p.credential:
                    "token_env": _p.credential.token_env
                if _p.tenant:
                    "tenant": _p.tenant
                if _p.selector:
                    "selector": _p.selector
                "labels": {"service": _p.labels.service, "version": _p.labels.version}
                "judge_by": _p.judge_by
            }
        "fail_on_explicit": sorted([c for c in r.fail_on_explicit if not h or c not in h.warn_on]) if r.fail_on_explicit not in [None, Undefined] else (sorted([c for c in h.fail_on if c not in h.warn_on]) if h else [])
    }
}

# One rule; `labels` are defaults the rule's own labels override.
_render_alert_rule = lambda r: AlertRule, labels: {str:str} -> any {
    {
        "alert": r.alert
        "expr": r.expr
        "for": r["for"]
        "interval": r.interval
        "keep_firing_for": r.keep_firing_for if r.keep_firing_for else None
        "labels": {"severity": "warning"} | labels | r.labels
        "annotations": r.annotations
        "enabled": r.enabled
    }
}

# `extra` are {rule, labels} pairs rendered after the env's own rules (a
# Telemetry's alerts, labelled with its service).
_render_alerts = lambda a: Alerts, extra: [any] = [] -> any {
    {
        "rules": [_render_alert_rule(r, {}) for r in a.rules] + [_render_alert_rule(x.rule, x.labels) for x in extra]
        "defaults": {id: {
            "enabled": d.enabled
            "labels": d.labels
            "for": d["for"] if d["for"] else None
            "params": d.params
        } for id, d in a.defaults}
        "routes": [{"match": r.match, "receiver": r.receiver, "continue": r.continue} for r in a.routes]
        "receivers": [{
            "name": r.name
            "type": r.type
            "url": r.url if r.url else None
            "secret": r.secret if r.secret else None
            "channel": r.channel if r.channel else None
            "severities": r.severities
            "always_alertnames": r.always_alertnames
        } for r in a.receivers]
        if a.heartbeats:
            "heartbeats": [{"name": h.name, "every": h.every, "grace": h.grace} if not h.schedule else {"name": h.name, "schedule": h.schedule, "timezone": h.timezone, "grace": h.grace} for h in a.heartbeats]
    }
}

# ---------------------------------------------------------------------------
# Telemetry (kcl/telemetry.k): every forge.Telemetry, resolved against where it
# attaches, as the `output.telemetry` list pkg/telemetry decodes into
# []telemetry.Target (pkg/telemetry/target.go is the contract; its Decode is
# strict, so a key added here must be added there).
#
#   attachment     source             runtime        identity
#   workload       workload:<name>    its runtime    selector app.kubernetes.io/name
#                                                    on a cluster or hosted, else
#                                                    127.0.0.1; namespace and
#                                                    cluster from its target
#   hostinfra      hostinfra:<name>   host           127.0.0.1
#   manifests      manifests[:<name>] cluster        the entry's selector/address,
#                                                    the group's cluster and
#                                                    namespace
#   observability  observability      cluster when   the entry's own
#                                     `cluster` is
#                                     set, else host
#
# A named port stays a name here (`port` 0, `port_name`), beside the attached
# entity's `ports`: Go resolves it and reports one that does not exist, with
# everything else KCL cannot check (RE2, service_name unique across
# attachments, the hosted rules).
# ---------------------------------------------------------------------------

_tel_port = lambda p: any -> {str:} {
    {"port": p} if typeof(p) == "int" else {"port": 0, "port_name": p}
}

_tel_secret = lambda s: any -> any {
    {k: v for k, v in {
        "secret": s.name
        "key": s.key
        "store_key": s.store_key
        "optional": True if s.optional else None
    } if v} if s else None
}

_tel_tls = lambda t: any -> any {
    {
        "insecure_skip_verify": t.insecure_skip_verify
        "ca": _tel_secret(t.ca)
        "server_name": t.server_name or ""
    } if t else None
}

_tel_metrics = lambda m: MetricsScrape -> any {
    _tel_port(m.port) | {
        "name": m.name or ""
        "path": m.path
        "params": m.params
        "scheme": m.scheme
        "interval": m.interval
        "timeout": m.timeout
        "allow": m.allow or ""
        "deny": m.deny or ""
        "counters": m.counters or ""
        "drop_labels": m.drop_labels
        "sample_limit": m.sample_limit
        "label_limit": m.label_limit
        "label_value_length_limit": m.label_value_length_limit
        "bearer_token": _tel_secret(m.bearer_token)
        "tls": _tel_tls(m.tls)
    }
}

_tel_profiles = lambda p: PprofScrape -> any {
    _tel_port(p.port) | {
        "path_prefix": p.path_prefix
        "types": p.types
        "interval": p.interval
        "cpu_seconds": p.cpu_seconds
        "scheme": p.scheme
        "bearer_token": _tel_secret(p.bearer_token)
        "tls": _tel_tls(p.tls)
    }
}

_tel_check = lambda c: HealthCheck -> any {
    _tel_port(c.port) | {
        "name": c.name or ""
        "kind": c.kind
        "path": c.path
        "scheme": c.scheme
        "interval": c.interval
    }
}

_tel_logs = lambda l: LogParse -> any {
    {
        "format": l.format
        "regex": l.regex or ""
        "timestamp": {"field": l.timestamp.field, "layout": l.timestamp.layout} if l.timestamp else None
        "severity": {"field": l.severity.field, "mapping": l.severity.mapping} if l.severity else None
        "body": l.body or ""
        "trace_id": l.trace_id or ""
        "span_id": l.span_id or ""
        "drop": l.drop
        "rules": [{
            "body_match": r.body_match or ""
            "field": r.field or ""
            "value_match": r.value_match or ""
            "from_severity": r.from_severity or ""
            "severity": r.severity
        } for r in l.rules]
    } if l else None
}

# OtlpPush, with each env value a literal or {ref, value}: the fact it names
# and that fact resolved on this runtime ("" where the runtime fills it).
_tel_otlp = lambda t: Telemetry, svc: str, rt: str, b: Bundle -> any {
    _o = t.otlp
    {
        "signals": _o.signals
        "protocol": _o.protocol
        "sampler_ratio": _o.sampler_ratio if _o.sampler_ratio else None
        "env": {k: ({"value": v} if typeof(v) == "str" else {"ref": v.key, "value": _tel_fact(v.key, t, svc, rt, b)}) for k, v in _o.env}
    } if _o else None
}

# origin is "default" for a target forge renders with no declaration of the
# project's (a ManagedDatabase's default and its operator's): collected like
# any other, but a deploy does not warn that it goes uncollected on a control
# plane that does not collect hosted telemetry yet (pkg/telemetry
# OriginDefault). Absent for a declared target.
_tel_target = lambda t: Telemetry, svc: str, source: str, attachment: str, rt: str, cluster: str, namespaces: [str], selector: {str:str}, address: str, ports: {str:int}, b: Bundle, origin: str = "" -> any {
    {
        "service_name": svc
        "scope": t.scope
        "source": source
        "attachment": attachment
        if origin:
            "origin": origin
        "runtime": rt
        "cluster": cluster
        "namespaces": namespaces
        "selector": selector
        "address": address
        "ports": ports
        "container": t.container or ""
        "isolated": t.isolated
        # Tri-state: absent is "auto" (kcl/telemetry.k network_policy).
        if t.network_policy in [True, False]:
            "network_policy": t.network_policy
        "metrics": [_tel_metrics(m) for m in t.metrics]
        "otlp": _tel_otlp(t, svc, rt, b)
        "logs": _tel_logs(t.logs)
        "profiles": [_tel_profiles(p) for p in t.profiles]
        "checks": [_tel_check(c) for c in t.checks]
        "dashboard": {"enabled": t.dashboard.enabled, "title": t.dashboard.title or ""}
        # forge.dashboards/v1 objects: obsdash runs each through
        # dashspec.ParseDashboard, the validator a release cut runs.
        "dashboards": [dashspec.dashboard_json(d) for d in t.dashboards]
        "default_alerts": t.default_alerts
    }
}

# A cluster workload's target is always scoped to its namespace (ClusterTarget
# requires one): an empty list would let the app.kubernetes.io/name selector
# match same-named pods of every namespace and stamp them as this service.
_tel_workload = lambda w: any, b: Bundle -> any {
    _rt = w.runtime
    _c = _rt.type == "cluster"
    _tel_target(w.telemetry, _tel_service_name(w), "workload:${w.name}", "workload", _rt.type, \
        _rt.target.cluster if _c else "", \
        [_rt.target.namespace] if _c else [], \
        {"app.kubernetes.io/name": w.name} if _rt.type in ["cluster", "hosted"] else {}, \
        "127.0.0.1" if _rt.type in ["host", "compose"] else "", \
        {p.name: p.port for p in w.ports} if w.ports else {}, b)
}

# A HostInfra's ports, by the names its Telemetry may use.
_tel_host_infra_ports = lambda d: HostInfra -> {str:int} {
    {"server": d.port} \
        | ({"monitor": d.nats_monitor_port} if d.nats_monitor_port else {}) \
        | ({"ui": d.temporal_ui_port} if d.temporal_ui_port else {}) \
        | ({"metrics": d.temporal_metrics_port} if d.temporal_metrics_port else {})
}

_tel_host_infra = lambda d: HostInfra, b: Bundle -> any {
    _tel_target(d.telemetry, d.telemetry.service_name or d.name, "hostinfra:${d.name}", "hostinfra", "host", \
        "", [], {}, "127.0.0.1", _tel_host_infra_ports(d), b)
}

_tel_manifests = lambda g: Manifests, t: Telemetry, pt: any, b: Bundle -> any {
    _ns = g.namespace or (pt.namespace if pt else "")
    _tel_target(t, t.service_name or g.name, "manifests:${g.name}" if g.name else "manifests", "manifests", "cluster", \
        g.cluster or (pt.cluster if pt else ""), \
        t.namespaces if t.namespaces else ([_ns] if _ns else []), \
        t.selector or {}, t.address or "", {}, b)
}

_tel_observability = lambda t: Telemetry, b: Bundle -> any {
    _tel_target(t, t.service_name, "observability", "observability", "cluster" if t.cluster else "host", \
        t.cluster or "", t.namespaces or [], t.selector or {}, t.address or "", {}, b)
}

# A ManagedDatabase's Telemetry (kcl/database_telemetry.k): its own, else
# the default unless default_telemetry is off.
_db_telemetry = lambda db: any, b: Bundle -> any {
    db.telemetry if db.telemetry else (managed_database_telemetry(db.name, _tel_ships(b, "metrics"), _tel_ships(b, "logs")) if db.default_telemetry else Undefined)
}

# Whether the env's observability ships signal c (metrics, logs). A default
# Telemetry leaves out what it does not: the node agent refuses a declared
# signal the env turned off, so a default carrying one would fail an env
# that rendered before the default existed.
_tel_ships = lambda b: Bundle, c: str -> bool {
    not (_obs_on(b) and _obs_category_off(b.observability.signals, c))
}

# Whether a database has a place a collector reaches: hosted, or a known
# cluster. A default is rendered only there, so a database the env does not
# place yet gains no target that would fail validation; a declared Telemetry
# renders anyway, and says so.
_db_placed = lambda db: any, b: Bundle -> bool {
    _p = _render_database(db, b)
    _p.runtime == "hosted" or bool(_p.cluster)
}

# Every database whose Telemetry renders: {db, t}, in declaration order.
_db_telemetries = lambda b: Bundle -> [any] {
    [{"db": db, "t": _db_telemetry(db, b)} for db in b.databases if db.telemetry or (db.default_telemetry and _db_placed(db, b))]
}

# A database's target: its CloudNativePG instances, by the label the
# operator puts on every pod of the Cluster forge renders (on Reliant Cloud, the
# platform places the namespace and cluster).
_tel_managed_database = lambda db: any, t: Telemetry, b: Bundle -> any {
    _p = _render_database(db, b)
    _hosted = _p.runtime == "hosted"
    _tel_target(t, t.service_name or managed_database_service_name(db.name), "manageddatabase:${db.name}", "manageddatabase", _p.runtime, \
        "" if _hosted else (_p.cluster or ""), \
        [_p.namespace] if not _hosted and _p.namespace else [], \
        {"cnpg.io/cluster": db.name}, "", MANAGED_DATABASE_PORTS, b, "" if db.telemetry else "default")
}

# A KeyValueStore's Telemetry (kcl/key_value_store_telemetry.k): its own,
# else the default unless default_telemetry is off. The default's alerts are
# scoped to the env, and present only where the env evaluates alerts.
_kvs_telemetry = lambda s: KeyValueStore, b: Bundle -> any {
    s.telemetry if s.telemetry else (key_value_store_telemetry(s.name, s.mode, b.env, _tel_ships(b, "metrics"), _tel_ships(b, "logs"), _obs_on(b)) if s.default_telemetry else Undefined)
}

# Every store whose Telemetry renders: {s, t}, in declaration order. Only a
# store forge or the platform runs (forge.OnCluster, forge.OnHosted) has a
# pod to watch; a store on the dev compose Valkey or forge.KeyValueStoreExternal
# renders no target, its declared telemetry included.
_kvs_telemetries = lambda b: Bundle -> [any] {
    [{"s": s, "t": _kvs_telemetry(s, b)} for s in b.key_value_stores if s.runtime.type in ["cluster", "hosted"] and (s.telemetry or (s.default_telemetry and (_tel_ships(b, "metrics") or _tel_ships(b, "logs"))))]
}

# A store's target: its pod, by the name label forge renders on it (on
# hosting, the platform places the namespace and cluster).
_tel_key_value_store = lambda s: KeyValueStore, t: Telemetry, b: Bundle -> any {
    _hosted = s.runtime.type == "hosted"
    _ns = "" if _hosted else (s.namespace or s.runtime.target.namespace)
    _tel_target(t, t.service_name or key_value_store_service_name(s.name), "keyvaluestore:${s.name}", "keyvaluestore", s.runtime.type, \
        "" if _hosted else (s.runtime.target.cluster or ""), \
        [_ns] if _ns else [], \
        {"app.kubernetes.io/name": s.name}, "", KEY_VALUE_STORE_PORTS, b, "" if s.telemetry else "default")
}

# Every Telemetry the env declares, beside its resolved service name:
# {t, svc}, in render order. A ManagedDatabase's default counts: it is the
# database's Telemetry until replaced.
_tel_declared = lambda b: Bundle -> [any] {
    _own = _tel_declared_own(b)
    _own + [{"t": t, "svc": t.service_name} for t in _ml_telemetry_of(b, [d.svc for d in _own])]
}

# The env's Telemetry before the ML stacks' derived scrapes: what replaces
# one of those by declaring its service name.
_tel_declared_own = lambda b: Bundle -> [any] {
    [{"t": w.telemetry, "svc": _tel_service_name(w)} for w in b.workloads if w.telemetry] \
        + [{"t": d.telemetry, "svc": d.telemetry.service_name or d.name} for d in b.infra if d.telemetry] \
        + [{"t": t, "svc": t.service_name or g.name} for g in b.manifests for t in g.telemetry] \
        + ([{"t": t, "svc": t.service_name} for t in b.observability.telemetry] if b.observability else []) \
        + [{"t": d.t, "svc": d.t.service_name or managed_database_service_name(d.db.name)} for d in _db_telemetries(b)] \
        + [{"t": d.t, "svc": d.t.service_name or key_value_store_service_name(d.s.name)} for d in _kvs_telemetries(b)]
}

# The Telemetry an env's ML stacks lower to (kcl/ml.k _ml_telemetry): one
# scrape per adopted component with a port, only when observability is on.
# `taken` are the service names the env declares itself.
_ml_telemetry_of = lambda b: Bundle, taken: [str] -> [Telemetry] {
    _ml_telemetry(b.ml_stacks, _obs_on(b), taken) if b.ml_stacks else []
}

# An ML stack's scrape, attached as Observability.telemetry is.
_tel_ml = lambda t: Telemetry, b: Bundle -> any {
    _tel_target(t, t.service_name, "ml-stack:" + t.cluster, "observability", "cluster", \
        t.cluster, t.namespaces or [], t.selector or {}, "", {}, b)
}

# The CloudNativePG operator's default targets: one per cluster holding a
# database that keeps its default telemetry, as `cloudnative-pg` (suffixed
# with the cluster when the databases span several), unless the env already
# declares a Telemetry of that service name, which replaces it.
_tel_cnpg_operators = lambda b: Bundle -> [any] {
    _places = [_render_database(db, b) for db in b.databases if db.default_telemetry]
    _clusters = sorted([c for c in {p.cluster: 1 for p in _places if p.runtime == "cluster" and p.cluster}])
    _taken = [d.svc for d in _tel_declared(b)]
    _named = [{
        "cluster": c
        "svc": CNPG_OPERATOR_SERVICE if len(_clusters) == 1 else CNPG_OPERATOR_SERVICE + "-" + regex.replace(c.lower(), r"[^-a-z0-9_.]", "-").strip("-_.")
    } for c in _clusters]
    [_tel_target(cnpg_operator_telemetry(o.cluster, o.svc, _tel_ships(b, "metrics"), _tel_ships(b, "logs")), o.svc, "manageddatabase-operator:${o.cluster}", "manageddatabase", "cluster", \
        o.cluster, [], {"app.kubernetes.io/name": "cloudnative-pg"}, "", {}, b, "default") for o in _named if o.svc not in _taken]
}

_render_telemetry = lambda b: Bundle -> [any] {
    _pt = _primary_target(b)
    [_tel_workload(w, b) for w in b.workloads if w.telemetry] \
        + [_tel_host_infra(d, b) for d in b.infra if d.telemetry] \
        + [_tel_manifests(g, t, _pt, b) for g in b.manifests for t in g.telemetry] \
        + ([_tel_observability(t, b) for t in b.observability.telemetry] if b.observability else []) \
        + [_tel_ml(t, b) for t in _ml_telemetry_of(b, [d.svc for d in _tel_declared_own(b)])] \
        + [_tel_managed_database(d.db, d.t, b) for d in _db_telemetries(b)] \
        + [_tel_key_value_store(d.s, d.t, b) for d in _kvs_telemetries(b)] \
        + _tel_cnpg_operators(b)
}

# ---------------------------------------------------------------------------
# SLOs (forge.Slo on Workload.slos): every ENABLED one, the env's patches
# applied, as the `output.slos` list the release shape records
# (release.ShapeSlo) plus what its burn-rate alerts are derived from
# (`alerts`, `labels`; internal/obsdash SloBurnRules). `service` is the
# service.name the workload's metrics carry.
# ---------------------------------------------------------------------------
_render_slos = lambda b: Bundle -> [any] {
    [{
        "workload": w.name
        "name": s.name
        "service": _tel_service_name(w)
        "kind": "availability" if _slo_set(s.availability) else "latency"
        "target": s.target
        "window_days": int(s.window[:-1])
        if s.selector.procedures:
            "procedures": sorted(s.selector.procedures)
        if s.selector.exclude_procedures:
            "exclude_procedures": sorted(s.selector.exclude_procedures)
        if _slo_set(s.latency):
            "latency_threshold": s.latency.threshold
        "min_requests": s.min_requests
        if s.description:
            "description": s.description
        "alerts": [{"long": x.long, "short": x.short, "factor": x.factor, "severity": x.severity} for x in s.alerts.windows] if s.alerts.enabled else []
        if s.labels:
            "labels": s.labels
    } for w in b.workloads for s in w.slos if s.enabled]
}

# The env-wide rules on SLOs: an objective is computed from the env's
# metrics, so it needs observability on; and an error budget may select
# only SLOs the env declares (a typo would judge nothing).
_check_slos = lambda b: Bundle -> bool {
    _keys = ["${w.name}/${s.name}" for w in b.workloads for s in w.slos if s.enabled]
    _workloads = [w.name for w in b.workloads for s in w.slos if s.enabled]
    _eb = b.delivery_policy.error_budget if b.delivery_policy and b.delivery_policy.error_budget else Undefined
    _unmatched = [sel for sel in _eb.slos if sel != "*" and sel not in _keys and not (sel.endswith("/*") and sel[:-2] in _workloads)] if _eb else []
    assert not _keys or _obs_on(b), \
        "This env declares SLOs ${_keys}, but its observability is unset or enabled = False: an SLO is computed from the env's rpc metrics. Set Bundle.observability, or disable them here (forge.patch_slos(..., {\"<slo>\": {enabled = False}}))"
    assert not _unmatched, \
        "Bundle.delivery_policy.error_budget selects ${_unmatched}, which name no enabled SLO of this env (it declares ${_keys or 'none'}). Name \"<workload>/<slo>\", \"<workload>/*\" or \"*\""
    True
}

# A Telemetry's alerts, as _render_alerts' extra rules: each labelled
# service = its service_name unless it sets one.
_tel_alert_rules = lambda b: Bundle -> [any] {
    [{"rule": r, "labels": {"service": d.svc}} for d in _tel_declared(b) for r in d.t.alerts]
}

# The env-wide rules on Telemetry: its alerts need a pipeline to evaluate, and
# share the env's one alert namespace.
_check_telemetry = lambda b: Bundle -> bool {
    _tel = [r.alert for d in _tel_declared(b) for r in d.t.alerts]
    _own = [r.alert for r in b.observability.alerts.rules] if b.observability else []
    _all = _own + _tel
    _dups = sorted([a for a in {a: 1 for a in _all if len([x for x in _all if x == a]) > 1}])
    assert not _tel or _obs_on(b), \
        "Telemetry declares alerts ${_tel}, but the env's observability is unset or enabled = False: alerts evaluate the env's telemetry. Set Bundle.observability, or drop the alerts"
    assert not _dups, \
        "Telemetry alerts ${_dups} are declared twice in this env (Observability.alerts.rules and every Telemetry.alerts share one namespace)"
    True
}

_render_managed_database_record = lambda db: any, part_of: str -> any {
    {
        apiVersion = "forge.dev/v1alpha1"
        kind = "ManagedDatabase"
        metadata = {
            name = db.name
            namespace = db.namespace
            labels = labels_lib.managed_labels(db.name, part_of) | {"forge.dev/cluster" = db.cluster}
        }
        spec = (tiers.managed_database_json(db.spec) | {"dashboards": _dashboards_spec(db.dashboards)}) if db.dashboards else db.spec
        if db.cluster_settings:
            clusterSettings = db.cluster_settings
    }
}

# A database's schema half (forge.Database): its dialect, migrations, ORM
# and migration safety, in the vocabulary forge.yaml's `database:` block
# uses, for the readers that act on it (`forge lint --migration-safety`,
# `forge db --db`, the ORM, the seeder). Only a database that declares
# `migrations` carries it, so one declared for provisioning or querying alone
# renders exactly as it did. Paths are normalised (_repo_rel_path).
_render_database_schema = lambda db: any -> {str:} {
    {
        "dialect": db.dialect
        "migrations": {
            "dir": _repo_rel_path(db.migrations.dir)
            "driver": db.migrations.driver
            if db.migrations.apply:
                "apply": db.migrations.apply
            if db.migrations.status:
                "status": db.migrations.status
            if db.migrations.$check:
                "check": db.migrations.$check
        }
        if db.orm:
            "orm": {"package": _repo_rel_path(db.orm.package)}
        if db.migration_safety:
            "migration_safety": {
                "enabled": db.migration_safety.enabled
                if db.migration_safety.unsafe_add_column:
                    "unsafe_add_column": db.migration_safety.unsafe_add_column
                if db.migration_safety.destructive_change:
                    "destructive_change": db.migration_safety.destructive_change
                if db.migration_safety.volatile_default:
                    "volatile_default": db.migration_safety.volatile_default
                if db.migration_safety.require_compat_declaration:
                    "require_compat_declaration": True
            }
    } if db.migrations else {}
}

# The Secret whose ca.crt verifies a database that takes its server certificate
# from an issuer (pkg/deploy.DatabaseServerCertificateSecret): what a reader of
# the database trusts instead of CloudNativePG's own <name>-ca.
_database_server_ca = lambda db: any -> {str:str} {
    {"server_ca_secret": db.name + "-server-tls"} if db.server and db.server.certificate else {}
}

# A database's placement: its runtime, else the primary cluster target.
_render_database = lambda db: any, bundle: Bundle -> any {
    _rt = _db_runtime(db)
    _target = (_rt.target if _rt.type == "cluster" else Undefined) if _rt else _primary_target(bundle)
    {
        "name": db.name
        "runtime": "hosted" if _rt and _rt.type == "hosted" else "cluster"
        "cluster": _target.cluster if _target else None
        "namespace": (db.namespace if db.namespace else _target.namespace) if _target else None
        "spec": tiers.managed_database_json(db.spec) | ({"dashboards": _dashboards_spec(db.dashboards)} if db.dashboards else {})
    } | _render_database_schema(db) | _database_server_ca(db)
}

# A schema-only database (Bundle.schema_only_databases): its name and its
# schema. Nothing runs or is reached for it, so it carries no placement.
_render_schema_only_database = lambda d: any -> any {
    {"name": d.name} | _render_database_schema(d)
}

# A hosted forge.Bucket as its forge.dev ManagedBucket: the name, and the
# spec the control plane's managedbucket operator reconciles.
_render_bucket = lambda b: Bucket -> any {
    {
        "name": b.name
        "runtime": "hosted"
        "spec": {k: _v for k, _v in {
            "publicRead": True if b.public_read else Undefined
            "corsOrigins": b.cors_origins if b.cors_origins else Undefined
            "deletionPolicy": b.deletion_policy
        } if _v != Undefined}
    }
}

# A hosted forge.Email as its forge.dev ManagedEmail: the name, and the spec
# the control plane's managedemail operator reconciles.
_render_email = lambda e: Email -> any {
    {
        "name": e.name
        "runtime": "hosted"
        "spec": {k: _v for k, _v in {
            "domain": e.domain if e.domain else Undefined
            "fromName": e.from_name if e.from_name else Undefined
            "fromLocal": e.from_local
            "replyTo": e.reply_to if e.reply_to else Undefined
        } if _v != Undefined}
    }
}

# A key-value store forge renders (forge.OnCluster) or the platform runs
# (forge.OnHosted), as `key_value_stores[]`: where it runs and the generated
# tier spec, the shape of a `databases[]` entry. A compose or external store
# is not one: it reaches its workloads as literals or a declared reference.
#
# `password_secret` is present only for a cluster store whose password forge
# mints (an env on forge.FileSecrets that supplies the Secret no other way):
# the secret-file name the CLI reads to write forge-kvs-<name>.
_render_key_value_store = lambda s: KeyValueStore, bundle: Bundle -> any {
    _cluster = s.runtime.type == "cluster"
    {
        "name": s.name
        "runtime": s.runtime.type
        "cluster": s.runtime.target.cluster if _cluster else None
        "namespace": _kvs_namespace(s) if _cluster else None
        "spec": tiers.managed_key_value_store_json(s.spec)
        if _kvs_minted(s, bundle.secret_provider, bundle.required_secrets):
            "password_secret": _kvs_password_secret(s.name)
    }
}

# A store on forge.OnCluster as its forge.dev ManagedKeyValueStore record in
# the target's namespace, which manifest extraction expands into the Valkey
# (pkg/deploy), exactly as a cluster ManagedDatabase record is expanded.
_render_managed_key_value_store_record = lambda kv: any, part_of: str -> any {
    {
        apiVersion = "forge.dev/v1alpha1"
        kind = "ManagedKeyValueStore"
        metadata = {
            name = kv.name
            namespace = kv.namespace
            labels = labels_lib.managed_labels(kv.name, part_of) | {"forge.dev/cluster" = kv.cluster}
        }
        spec = kv.spec
    }
}

# A forge.Bucket as release.ShapeBucket: its name, its runtime kind, and for a
# BucketOnS3 the real bucket (the declared one, else the name) and endpoint. A
# MinIO bucket is its name on a loopback server, and a hosted one's cloud name
# is the platform's (ManagedBucket status), so neither records more.
_render_declared_bucket = lambda b: Bucket -> any {
    {k: _v for k, _v in {
        "name": b.name
        "runtime_kind": b.runtime.type
        "public_read": True if b.public_read else Undefined
        "bucket": (b.runtime.bucket or b.name) if b.runtime.type == "s3" else Undefined
        "endpoint": b.runtime.endpoint.rstrip("/") if b.runtime.type == "s3" else Undefined
    } if _v != Undefined}
}

# An ExternalDatabase as `forge db query` reads it: where its Service is and
# how to sign in. Nothing is deployed for it, so it reaches no manifest.
_render_external_database = lambda x: any, bundle: Bundle -> any {
    _target = x.runtime.target if x.runtime else _primary_target(bundle)
    _namespace = (x.namespace if x.namespace else _target.namespace) if _target else None
    assert x.sslmode != "verify-full" or _namespace, "ExternalDatabase '${x.name}': verify-full needs a namespace for its CA source and Service DNS identity"
    {
        "name": x.name
        "cluster": _target.cluster if _target else None
        "namespace": _namespace
        "service": x.service
        if x.host:
            "host": x.host
        "database": x.database
        "username": x.username
        "password_secret": _database_password_secret(x)
        "password_key": x.password_key
        "sslmode": x.sslmode
        if x.ca_secret:
            "ca_secret": x.ca_secret
        if x.ca_configmap:
            "ca_configmap": x.ca_configmap
        if x.ca_key:
            "ca_key": x.ca_key
        if x.tls_server_name:
            "tls_server_name": x.tls_server_name
        "reach": x.reach
        "port": x.port
        # Only the CLI reads it, so the default is left out.
        if x.query_via and x.query_via != "port_forward":
            "query_via": x.query_via
    } | _render_database_schema(x)
}

# The Namespaces the cluster runtime deploys into, one per (cluster,
# namespace), primary target first. RenderWorkloads does not emit them: the
# namespace belongs to the ENV (restricted PSA, forge.dev/env), not to a
# workload.
#
# EVERY Namespace is stamped with its own cluster, including the primary's —
# the rule _raw_manifests already follows, and for the same reason. The deploy
# router replicates an object carrying no forge.dev/cluster to every cluster
# of a multi-cluster env rather than guessing a primary, so leaving the
# primary's Namespace unstamped sent it to every cluster AND made it collide
# with the stamped Namespace each of those clusters already had. Two
# documents then reached one (cluster, Namespace, name) with different bodies,
# which `kubectl apply` resolves last-wins — silently deciding a namespace's
# pod-security level by document order.
_namespaces = lambda b: Bundle, entities: [any] -> [any] {
    _pt = _primary_target(b)
    _pairs = ([[_pt.cluster, _pt.namespace]] if _pt else []) \
        + [[e.runtime.cluster, e.runtime.namespace] for e in entities if e.runtime.type == "cluster"] \
        + [[s.runtime.target.cluster, _kvs_namespace(s)] for s in b.key_value_stores if s.runtime.type == "cluster"] \
        + ([[_openbao(b).cluster, _openbao(b).namespace]] if b.openbao else [])
    _uniq = {"${p[0]}/${p[1]}": p for p in _pairs}
    [_with_preview_meta(_render_namespace(p[1], p[0], _pt), b) for _, p in _uniq]
}

_render_namespace = lambda namespace: str, context: str, primary: any -> any {
    {
        apiVersion = "v1"
        kind = "Namespace"
        metadata = {
            name = namespace
            labels = {
                "app.kubernetes.io/managed-by" = "forge"
                "pod-security.kubernetes.io/enforce" = "restricted"
                "pod-security.kubernetes.io/audit" = "restricted"
                "pod-security.kubernetes.io/warn" = "restricted"
            } | ({"forge.dev/cluster" = context} if context else {})
        }
    }
}

# A PREVIEW INSTANCE's namespaces say so (Bundle.preview), so `forge env gc`
# finds an expired preview on a cluster you operate from the cluster alone —
# the CI runner that created it is long gone. The labels are the selector; the
# expiry is an annotation, because a label value cannot hold a timestamp.
_with_preview_meta = lambda ns: any, b: Bundle -> any {
    {
        apiVersion = ns.apiVersion
        kind = ns.kind
        metadata = {
            name = ns.metadata.name
            labels = ns.metadata.labels | {"forge.dev/preview-of" = b.preview.of, "forge.dev/preview" = b.env if b.env else "true"}
            annotations = {"forge.dev/expires-at" = b.preview.expires_at}
        }
    } if b.preview else ns
}

# ---------------------------------------------------------------------------
# forge.OpenBao (lib/openbao.k). Unset renders nothing.
# ---------------------------------------------------------------------------

# The lowering of Bundle.openbao, or Undefined: the OpenBao record, the
# resolved block, and the prerequisite Secrets. The store runs on its own
# `runtime` target, else the env's primary one.
_store_cluster_id = lambda b: Bundle, t: ClusterTarget -> str {
    _wl = [w.runtime.target.connected_cluster for w in b.workloads if w.runtime and w.runtime.type == "cluster" and w.runtime.target.cluster == t.cluster and w.runtime.target.connected_cluster]
    _eso = [e.cluster.connected_cluster for e in b.external_secrets_operators if typeof(e.cluster) == "ClusterTarget" and e.cluster.cluster == t.cluster and e.cluster.connected_cluster]
    (b.connected_clusters[t.cluster] if t.cluster in b.connected_clusters else "") or t.connected_cluster or (_wl[0] if _wl else "") or (_eso[0] if _eso else "") or t.cluster
}

_openbao = lambda b: Bundle -> any {
    _rt = b.openbao.runtime if b.openbao else Undefined
    _target = _rt.target if _rt else _primary_target(b)
    _owner = "openbao-" + b.openbao.namespace + "-" + b.openbao.name if b.openbao else ""
    _image = workload_image_ref_for(_owner, "container:openbao", b.openbao.image, b.image_tag) if b.openbao else ""
    _kubectl = workload_image_ref_for(_owner, "container:converge", b.openbao.kubectl_image, b.image_tag) if b.openbao else ""
    _proxy_needed = b.openbao and b.openbao.storage.type == "postgres" and b.openbao.storage.cloudsql_instance
    _proxy = workload_image_ref_for(_owner, "init:cloud-sql-proxy", b.openbao.cloud_sql_proxy_image, b.image_tag) if _proxy_needed else ""
    openbao_lib.render(b.openbao | {image = _image, kubectl_image = _kubectl, cloud_sql_proxy_image = _proxy or b.openbao.cloud_sql_proxy_image}, {
        release_owner = _owner
        release_inputs = {"container:openbao" = _image, "container:converge" = _kubectl} | ({"init:cloud-sql-proxy" = _proxy} if _proxy_needed else {})
        project = b.project
        env = labels_lib.env_value(b.env)
        target = _target
        # The id SF5's SecretStores log in under (lib/external_secret.k
        # _cluster_id, which is private to that module): the mount, role and
        # audience this component grants must be the ones a SecretStore asks
        # for. Pinned together by TestOpenBaoAndExternalSecretAgreeOnTheClusterID.
        cluster_id = _store_cluster_id(b, _target) if _target else ""
        secrets = b.required_secrets + _database_credential_secrets(b)
        # Which other cluster a store-backed Secret is delivered to ("" = the
        # store's own), by the same rule its SecretStore is rendered with: the
        # grant follows the login.
        remote_cluster_of = lambda src: any -> str {
            es_lib.remote_cluster_id(b, _primary_target(b), src, _target.cluster if _target else "", _store_cluster_id(b, _target) if _target else "")
        }
        trusted = [{id = es_lib.cluster_store_id(b, _primary_target(b), t.cluster.cluster), context = t.cluster.cluster, issuer = t.issuer} for t in b.openbao.trusted_clusters]
        eso_namespaces = [e.namespace for e in b.external_secrets_operators if _target and _eso_context(e) == _target.cluster]
        bootstrap_source = b.bootstrap_source
        gateways = b.gateways
        ingress_cluster = _primary_target(b).cluster if _primary_target(b) else ""
        ingress_namespace = _primary_target(b).namespace if _primary_target(b) else ""
        lifecycle = b.lifecycle
    }) if b.openbao else Undefined
}

# The Namespaces the env's bundle Installs need (kcl/ml.k _ml_namespaces),
# less those the env renders itself (_namespaces) or declares in a
# forge.Manifests group, on the same cluster.
_ml_namespaces_of = lambda b: Bundle, entities: [any] -> [any] {
    _pt = _primary_target(b)
    _forge = ["${n.metadata.labels['forge.dev/cluster']}/${n.metadata.name}" for n in _namespaces(b, entities)]
    _declared = ["${g.cluster or (_pt.cluster if _pt else '')}/${m.metadata.name}" for g in b.manifests for m in g.objects if m.kind == "Namespace" and m.metadata and m.metadata.name]
    _ml_namespaces(b.ml_stacks, eso_lib.eso_owner(b.project, b.env), _forge + _declared) if b.ml_stacks else []
}

# The names the ML remediation executor renders under
# (docs/proposals/ml-remediation.md §2.1, §4.4). Fixed, so `forge cluster
# connect` pins escalate and bind to exactly these.
ML_REMEDIATOR_NAME: str = "forge-ml-remediator"
ML_REMEDIATION_OBSERVE_ROLE: str = "forge-ml-remediation-observe"
ML_REMEDIATION_ACT_ROLE: str = "forge-ml-remediation-act"
# The paths the executor reads (cmd/forge-ml-remediator).
_ML_REMEDIATOR_POLICY_DIR: str = "/etc/forge-ml-remediation"
_ML_REMEDIATOR_TOKEN_DIR: str = "/var/run/secrets/forge.dev/ml-remediator"
_ML_REMEDIATOR_KEY_DIR: str = "/var/run/secrets/forge.dev/ml-remediator-key"

# What the executor may read in recommend and act (§4.4): the run state, and
# Events to write its local record. It reads Events back only in its own
# namespace (the Role below): replay trusts no other namespace's Events.
_ML_REMEDIATION_OBSERVE_RULES: [any] = [
    {apiGroups = [""], resources = ["nodes", "pods"], verbs = ["get", "list", "watch"]}
    {apiGroups = [""], resources = ["events"], verbs = ["create"]}
    {apiGroups = ["batch"], resources = ["jobs"], verbs = ["get", "list", "watch"]}
    {apiGroups = ["jobset.x-k8s.io"], resources = ["jobsets"], verbs = ["get", "list", "watch"]}
    {apiGroups = ["trainer.kubeflow.org"], resources = ["trainjobs"], verbs = ["get", "list", "watch"]}
    {apiGroups = ["kueue.x-k8s.io"], resources = ["workloads", "clusterqueues", "localqueues"], verbs = ["get", "list", "watch"]}
]

# The executor's objects for each stack whose executor renders
# (kcl/ml.k _ml_remediation_executor): its ServiceAccount, the observe
# ClusterRole and binding, the Lease Role and binding in its namespace, a
# copy of the policy ConfigMap there when that is not the stack's namespace,
# and the Deployment. The Namespace comes from kcl/ml.k _ml_namespaces.
_ml_remediation_executor_objects = lambda b: Bundle, owner: str, part_of: str -> [any] {
    _cp = _ml_cp_url(b)
    _stacks = [[s, _cps_connected(s.cluster.cluster, s.cluster, b.workloads, b.cluster_target, b.connected_clusters)] for s in _ml_remediation_executor_stacks(b.ml_stacks)]
    sum([_ml_remediator_stack(p[0], _ml_remediation_executor(p[0]), owner, part_of, _cp, p[1]) for p in _stacks], [])
}

# The control plane the executor reports to: the env's, or "" (offline).
_ml_cp_url = lambda b: Bundle -> str {
    b.control_plane.endpoint if b.control_plane and b.control_plane.endpoint else ""
}

_ml_remediator_labels = lambda s: any, owner: str, part_of: str, component: str -> {str:str} {
    {
        "app.kubernetes.io/name" = ML_REMEDIATOR_NAME
        "app.kubernetes.io/managed-by" = "forge"
        "app.kubernetes.io/part-of" = part_of
        "forge.dev/component-owner" = owner
        "forge.dev/component" = component
        "forge.dev/cluster" = s.cluster.cluster
    }
}

_ml_remediator_stack = lambda s: any, e: any, owner: str, part_of: str, cp_url: str, cluster_id: str -> [any] {
    # control-plane#4871's workload-identity exchange is bound to an org and
    # refuses one that names none, so an executor that reports to a control
    # plane cannot run without it.
    assert not cp_url or e.org_id.strip(), \
        "MLStack on cluster '${s.cluster.cluster}': forge.RemediationExecutor reports to the control plane (${cp_url}), whose token exchange needs the organization: set `org_id = \"<org id>\"` on the executor (`forge cloud cluster list --json` shows it), or set `executor = False` to render no executor"
    _ns = e.namespace
    _labels = _ml_remediator_labels(s, owner, part_of, "ml-remediation-executor")
    _policy = _ml_compact_json(_ml_remediation_render([s])[0])
    _sa = [{kind = "ServiceAccount", name = ML_REMEDIATOR_NAME, namespace = _ns}]
    [
        {
            apiVersion = "v1"
            kind = "ServiceAccount"
            metadata = {name = ML_REMEDIATOR_NAME, namespace = _ns, labels = _labels}
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "ClusterRole"
            metadata = {name = ML_REMEDIATION_OBSERVE_ROLE, labels = _labels}
            rules = _ML_REMEDIATION_OBSERVE_RULES
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "ClusterRoleBinding"
            metadata = {name = ML_REMEDIATION_OBSERVE_ROLE, labels = _labels}
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "ClusterRole", name = ML_REMEDIATION_OBSERVE_ROLE}
            subjects = _sa
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "Role"
            metadata = {name = ML_REMEDIATOR_NAME, namespace = _ns, labels = _labels}
            rules = [
                {apiGroups = ["coordination.k8s.io"], resources = ["leases"], verbs = ["create"]}
                {apiGroups = ["coordination.k8s.io"], resources = ["leases"], resourceNames = [ML_REMEDIATOR_NAME], verbs = ["get", "update", "patch"]}
                {apiGroups = [""], resources = ["configmaps"], resourceNames = [ML_REMEDIATION_CONFIG_MAP], verbs = ["get"]}
                # Its replayable record (internal/mlremediator Recorder).
                {apiGroups = [""], resources = ["events"], verbs = ["list"]}
            ]
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "RoleBinding"
            metadata = {name = ML_REMEDIATOR_NAME, namespace = _ns, labels = _labels}
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "Role", name = ML_REMEDIATOR_NAME}
            subjects = _sa
        }
    ] + (_ml_remediator_act(s, _ns, _labels) if s.remediation.mode == "act" else []) + ([{
        apiVersion = "v1"
        kind = "ConfigMap"
        metadata = {name = ML_REMEDIATION_CONFIG_MAP, namespace = _ns, labels = _labels}
        data = {"policy.json" = _policy}
    }] if _ns != s.cluster.namespace else []) + [{
        apiVersion = "apps/v1"
        kind = "Deployment"
        metadata = {name = ML_REMEDIATOR_NAME, namespace = _ns, labels = _labels}
        spec = {
            replicas = e.replicas
            selector.matchLabels = {"app.kubernetes.io/name" = ML_REMEDIATOR_NAME}
            template = {
                metadata = {
                    labels = _labels
                    # A policy change rolls the Deployment.
                    annotations = {"forge.dev/ml-remediation-policy-sha256" = crypto.sha256(_policy)}
                }
                spec = {
                    serviceAccountName = ML_REMEDIATOR_NAME
                    securityContext = {runAsNonRoot = True, runAsUser = 65532, runAsGroup = 65532, seccompProfile.type = "RuntimeDefault"}
                    containers = [{
                        name = "executor"
                        image = e.image
                        args = ["--health-probe-bind-address=:8081"]
                        env = [
                            {name = "FORGE_ML_REMEDIATION_POLICY", value = _ML_REMEDIATOR_POLICY_DIR + "/policy.json"}
                            {name = "FORGE_CONTROL_PLANE_URL", value = cp_url}
                            {name = "FORGE_CLUSTER_ID", value = cluster_id}
                            {name = "FORGE_ORG_ID", value = e.org_id}
                            # "key": authenticate only with the delivered key (R3 b).
                            {name = "FORGE_ML_REMEDIATOR_CREDENTIAL", value = e.credential}
                            {name = "POD_NAMESPACE", valueFrom.fieldRef.fieldPath = "metadata.namespace"}
                            {name = "POD_NAME", valueFrom.fieldRef.fieldPath = "metadata.name"}
                        ]
                        ports = [{name = "health", containerPort = 8081}]
                        livenessProbe = {httpGet = {path = "/healthz", port = "health"}, periodSeconds = 20}
                        readinessProbe = {httpGet = {path = "/readyz", port = "health"}, periodSeconds = 10}
                        resources = e.resources
                        securityContext = {readOnlyRootFilesystem = True, allowPrivilegeEscalation = False, capabilities.drop = ["ALL"]}
                        volumeMounts = [
                            {name = "policy", mountPath = _ML_REMEDIATOR_POLICY_DIR, readOnly = True}
                            {name = "token", mountPath = _ML_REMEDIATOR_TOKEN_DIR, readOnly = True}
                            {name = "key", mountPath = _ML_REMEDIATOR_KEY_DIR, readOnly = True}
                        ]
                    }]
                    volumes = [
                        {name = "policy", configMap.name = ML_REMEDIATION_CONFIG_MAP}
                        # Its identity to the control plane (R3): a projected
                        # token whose audience is the control plane's URL.
                        {name = "token", projected.sources = [{serviceAccountToken = {
                            audience = cp_url or ML_REMEDIATOR_NAME, expirationSeconds = 3600, path = "token"}}]}
                        # The fallback key (R3 b), when the control plane
                        # delivers one.
                        {name = "key", secret = {secretName = ML_REMEDIATOR_KEY_SECRET, optional = True}}
                    ]
                }
            }
        }
    }]
}

# What act adds (§4.4): the act ClusterRole (patch nodes) and its binding,
# a Role and RoleBinding in each declared training namespace (delete pods,
# patch jobsets), and the ValidatingAdmissionPolicy
# that narrows those writes to what the executor does, matched on its exact
# ServiceAccount username and failing closed.
_ml_remediator_act = lambda s: any, ns: str, labels: {str:str} -> [any] {
    _sa = [{kind = "ServiceAccount", name = ML_REMEDIATOR_NAME, namespace = ns}]
    _user = "system:serviceaccount:${ns}:${ML_REMEDIATOR_NAME}"
    [
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "ClusterRole"
            metadata = {name = ML_REMEDIATION_ACT_ROLE, labels = labels}
            rules = [{apiGroups = [""], resources = ["nodes"], verbs = ["patch"]}]
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "ClusterRoleBinding"
            metadata = {name = ML_REMEDIATION_ACT_ROLE, labels = labels}
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "ClusterRole", name = ML_REMEDIATION_ACT_ROLE}
            subjects = _sa
        }
    ] + [o for tns in s.remediation.namespaces for o in [
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "Role"
            metadata = {name = ML_REMEDIATION_ACT_ROLE, namespace = tns, labels = labels}
            rules = [
                {apiGroups = [""], resources = ["pods"], verbs = ["delete"]}
                {apiGroups = ["jobset.x-k8s.io"], resources = ["jobsets"], verbs = ["patch"]}
                # A rewind's ConfigMap (forge-rewind-<JobSet>), applied
                # server-side; no get or list, so no other ConfigMap is read.
                # The admission policy narrows the writes to that ConfigMap.
                {apiGroups = [""], resources = ["configmaps"], verbs = ["create", "patch", "delete"]}
            ]
        }
        {
            apiVersion = "rbac.authorization.k8s.io/v1"
            kind = "RoleBinding"
            metadata = {name = ML_REMEDIATION_ACT_ROLE, namespace = tns, labels = labels}
            roleRef = {apiGroup = "rbac.authorization.k8s.io", kind = "Role", name = ML_REMEDIATION_ACT_ROLE}
            subjects = _sa
        }
    ]] + [
        {
            apiVersion = "admissionregistration.k8s.io/v1"
            kind = "ValidatingAdmissionPolicy"
            metadata = {name = ML_REMEDIATION_CONFIG_MAP, labels = labels}
            spec = _ml_remediation_vap_spec(_user, s.remediation.namespaces)
        }
        {
            apiVersion = "admissionregistration.k8s.io/v1"
            kind = "ValidatingAdmissionPolicyBinding"
            metadata = {name = ML_REMEDIATION_CONFIG_MAP, labels = labels}
            spec = {policyName = ML_REMEDIATION_CONFIG_MAP, validationActions = ["Deny"]}
        }
    ]
}

# The admission policy's spec (§4.4). RBAC cannot narrow a Node patch to one
# field, a JobSet patch to one annotation, or a delete to one kind of pod;
# this does, for the executor's identity only. A request that matches and
# fails a validation is denied; an evaluation error is a denial
# (failurePolicy Fail).
_ml_remediation_vap_spec = lambda user: str, namespaces: [str] -> any {
    _nss = "[" + ", ".join(["'" + n + "'" for n in namespaces]) + "]"
    {
        failurePolicy = "Fail"
        matchConstraints.resourceRules = [
            {apiGroups = [""], apiVersions = ["v1"], operations = ["UPDATE"], resources = ["nodes"]}
            {apiGroups = [""], apiVersions = ["v1"], operations = ["DELETE"], resources = ["pods"]}
            {apiGroups = [""], apiVersions = ["v1"], operations = ["CREATE"], resources = ["pods/eviction"]}
            {apiGroups = ["jobset.x-k8s.io"], apiVersions = ["*"], operations = ["CREATE", "UPDATE", "DELETE"], resources = ["jobsets", "jobsets/status"]}
            {apiGroups = [""], apiVersions = ["v1"], operations = ["CREATE", "UPDATE", "DELETE"], resources = ["configmaps"]}
        ]
        matchConditions = [{name = "the-executor", expression = "request.userInfo.username == '${user}'"}]
        variables = [
            {name = "res", expression = "request.resource.resource + (has(request.subResource) && request.subResource != '' ? '/' + request.subResource : '')"}
            {name = "oldAnn", expression = "oldObject != null && has(oldObject.metadata.annotations) ? oldObject.metadata.annotations : {}"}
            {name = "newAnn", expression = "object != null && has(object.metadata.annotations) ? object.metadata.annotations : {}"}
            {name = "oldLabels", expression = "oldObject != null && has(oldObject.metadata.labels) ? oldObject.metadata.labels : {}"}
            {name = "newLabels", expression = "object != null && has(object.metadata.labels) ? object.metadata.labels : {}"}
            {name = "nodeOrJobSet", expression = "variables.res == 'nodes' || variables.res == 'jobsets'"}
        ]
        validations = [
            {
                expression = "variables.res != 'nodes' || !(has(oldObject.spec.unschedulable) && oldObject.spec.unschedulable) || (has(object.spec.unschedulable) && object.spec.unschedulable)"
                message = "forge-ml-remediator may cordon a node (spec.unschedulable false to true), never uncordon it"
            }
            {
                expression = "variables.res != 'nodes' || ((has(object.spec.providerID) ? object.spec.providerID : '') == (has(oldObject.spec.providerID) ? oldObject.spec.providerID : '') && (has(object.spec.podCIDR) ? object.spec.podCIDR : '') == (has(oldObject.spec.podCIDR) ? oldObject.spec.podCIDR : '') && (has(object.spec.podCIDRs) ? object.spec.podCIDRs : []) == (has(oldObject.spec.podCIDRs) ? oldObject.spec.podCIDRs : []))"
                message = "forge-ml-remediator may change no node spec field but spec.unschedulable and forge.dev/ taints"
            }
            {
                expression = "variables.res != 'nodes' || (has(object.spec.taints) ? object.spec.taints : []).filter(t, !t.key.startsWith('forge.dev/')) == (has(oldObject.spec.taints) ? oldObject.spec.taints : []).filter(t, !t.key.startsWith('forge.dev/'))"
                message = "forge-ml-remediator may change only taints whose key starts with forge.dev/"
            }
            {
                expression = "variables.res != 'nodes' || (variables.oldAnn.all(k, k.startsWith('forge.dev/remediation') || (k in variables.newAnn && variables.newAnn[k] == variables.oldAnn[k])) && variables.newAnn.all(k, k.startsWith('forge.dev/remediation') || k in variables.oldAnn))"
                message = "forge-ml-remediator may change only node annotations whose key starts with forge.dev/remediation"
            }
            {
                expression = "!variables.nodeOrJobSet || (variables.newLabels == variables.oldLabels && (has(object.metadata.ownerReferences) ? object.metadata.ownerReferences : []) == (has(oldObject.metadata.ownerReferences) ? oldObject.metadata.ownerReferences : []) && (has(object.metadata.finalizers) ? object.metadata.finalizers : []) == (has(oldObject.metadata.finalizers) ? oldObject.metadata.finalizers : []))"
                message = "forge-ml-remediator may not change labels, owner references or finalizers"
            }
            {
                expression = "!variables.res.startsWith('jobsets') || (variables.res == 'jobsets' && request.operation == 'UPDATE' && request.namespace in ${_nss})"
                message = "forge-ml-remediator may only update a JobSet in a declared training namespace: no create, delete or status write"
            }
            {
                expression = "variables.res != 'jobsets' || (object.spec == oldObject.spec && has(object.status) == has(oldObject.status) && (!has(object.status) || object.status == oldObject.status))"
                message = "forge-ml-remediator may not change a JobSet's spec or status"
            }
            {
                expression = "variables.res != 'jobsets' || (variables.oldAnn.all(k, k == 'forge.dev/remediation' || (k in variables.newAnn && variables.newAnn[k] == variables.oldAnn[k])) && variables.newAnn.all(k, k == 'forge.dev/remediation' || k in variables.oldAnn) && 'forge.dev/remediation' in variables.newAnn && variables.newAnn['forge.dev/remediation'] != '')"
                message = "forge-ml-remediator may only set a JobSet's forge.dev/remediation completion annotation, to a non-empty action id"
            }
            {
                expression = "variables.res != 'pods' || (request.namespace in ${_nss} && 'batch.kubernetes.io/job-completion-index' in variables.oldLabels)"
                message = "forge-ml-remediator may delete only a Job or JobSet pod (one carrying batch.kubernetes.io/job-completion-index) in a declared training namespace"
            }
            {
                expression = "variables.res != 'configmaps' || (request.namespace in ${_nss} && (object != null ? object.metadata.name : oldObject.metadata.name).startsWith('forge-rewind-'))"
                message = "forge-ml-remediator may write only a rewind's ConfigMap (forge-rewind-<JobSet>) in a declared training namespace"
            }
            {
                expression = "variables.res != 'configmaps' || ((object == null || ('forge.dev/component' in variables.newLabels && variables.newLabels['forge.dev/component'] == 'ml-rewind')) && (oldObject == null || ('forge.dev/component' in variables.oldLabels && variables.oldLabels['forge.dev/component'] == 'ml-rewind')))"
                message = "forge-ml-remediator may write or delete only a ConfigMap labelled forge.dev/component=ml-rewind, never another one"
            }
            {
                expression = "variables.res != 'configmaps' || object == null || (!has(object.binaryData) && (!has(object.data) || object.data.all(k, k in ['FORGE_RESUME_FROM', 'FORGE_RESUME_ATTEMPT', 'FORGE_SKIP_DATA', 'FORGE_REWIND_ACTION'])))"
                message = "a rewind's ConfigMap carries only FORGE_RESUME_FROM, FORGE_RESUME_ATTEMPT, FORGE_SKIP_DATA and FORGE_REWIND_ACTION"
            }
            {
                expression = "variables.res != 'pods/eviction'"
                message = "forge-ml-remediator's evictions are refused: the evicted pod cannot be checked at admission, so the executor deletes a run's own pods instead"
            }
        ]
    }
}

# ---------------------------------------------------------------------------
# KubeconfigSecret {credential = "projected"} (lib/projected_kubeconfig.k):
# objects of the release, placed with the workloads that mount them.
# ---------------------------------------------------------------------------

_projected_kubeconfigs = lambda b: Bundle -> [any] {
    [k for k in b.kubeconfig_secrets if k.credential == "projected"]
}

# Every `source.kubeconfig` volume of a cluster workload, with its workload.
_kubeconfig_mounts = lambda workloads: [any] -> [any] {
    [{reader = w, volume = v} for w in workloads if w.runtime and w.runtime.type == "cluster" and w.kind != "tool" for v in (w.volumes or []) if v.source and v.source.kubeconfig]
}

_mounts_of = lambda mounts: [any], decl: str -> [any] {
    [m for m in mounts if m.volume.source.kubeconfig.configMap == decl]
}

# Why mount m cannot read declaration k, or "".
_kubeconfig_mount_problem = lambda k: any, m: any -> str {
    _target = m.reader.runtime.target
    _key = m.volume.source.kubeconfig.key or "kubeconfig"
    _why = "it runs on '" + _target.cluster + "', not in_cluster '" + k.in_cluster + "'" if _target.cluster != k.in_cluster else ( \
        "it runs in namespace '" + _target.namespace + "', not the declared '" + k.namespace + "' (leave namespace unset)" if k.namespace and _target.namespace != k.namespace else ( \
        "source.kubeconfig.key is '" + _key + "' and the declaration's key is '" + k.key + "'" if _key != k.key else ""))
    "${m.reader.name} mounts '${k.name}': ${_why}" if _why else ""
}

_check_projected_kubeconfigs = lambda b: Bundle -> bool {
    _decls = _projected_kubeconfigs(b)
    _mounts = _kubeconfig_mounts(b.workloads)
    _names = [k.name for k in _decls]
    _undeclared = ["${m.reader.name}: ${m.volume.source.kubeconfig.configMap}" for m in _mounts if m.volume.source.kubeconfig.configMap not in _names]
    assert len(_undeclared) == 0, \
        "a source.kubeconfig volume names a kubeconfig the Bundle does not declare (" + ", ".join(_undeclared) + "): add a forge.KubeconfigSecret of that name with credential = \"projected\" to Bundle.kubeconfig_secrets"
    _unread = [k.name for k in _decls if len(_mounts_of(_mounts, k.name)) == 0]
    assert len(_unread) == 0, \
        "KubeconfigSecret ${_unread}: credential = \"projected\" binds its rules to the ServiceAccount of each cluster workload that mounts it, and none does. Add a volume with source.kubeconfig.configMap set to its name, or, for a reader forge does not run here, keep the credential in a secret store and declare a forge.ExternalSecret with a source"
    _all = [_kubeconfig_mount_problem(k, m) for k in _decls for m in _mounts_of(_mounts, k.name)]
    _bad = [p for p in _all if p]
    assert len(_bad) == 0, "projected kubeconfig:\n  - " + "\n  - ".join(_bad)
    True
}

# One ConfigMap and grant per (declaration, reading namespace). With one
# reading workload they are its objects, so `--target` ships them with it.
_projected_kubeconfig_manifests = lambda b: Bundle -> [any] {
    _mounts = _kubeconfig_mounts(b.workloads)
    [item for k in _projected_kubeconfigs(b) for ns in sorted({m.reader.runtime.target.namespace: 0 for m in _mounts_of(_mounts, k.name)}) \
        for item in _projected_kubeconfig_objects(k, ns, [m.reader for m in _mounts_of(_mounts, k.name) if m.reader.runtime.target.namespace == ns], b.project)]
}

_projected_kubeconfig_objects = lambda k: any, ns: str, readers: [any], project: str -> [any] {
    _owners = sorted({w.name: 0 for w in readers})
    _accounts = sorted({(w.serviceAccount or w.name): 0 for w in readers})
    _objects = pkc_lib.objects(k.name, k.key, k.context_name, ns, k.service_account.rules, k.service_account.namespaces, _accounts)
    _labelled = [_stamp_unit(_stamp_owner(m, _owners[0], project), readers[0].delivery_unit) for m in _objects] if len(_owners) == 1 else \
        [m | {metadata = m.metadata | {labels = {"app.kubernetes.io/managed-by" = "forge", "app.kubernetes.io/part-of" = project or ns}}} for m in _objects]
    [_stamp_cluster(m, k.in_cluster) for m in _labelled]
}

_manifests = lambda b: Bundle, entities: [any] -> [any] {
    _pt = _primary_target(b)
    _ns = _pt.namespace if _pt else ""
    _project = b.project
    _dbs = [_render_database(db, b) | {"cluster_settings": _database_cluster_settings(db, b)} for db in b.databases]
    labels_lib.stamp_env_all(
        [_render_runtime_class_manifest(rc, _ns, _project) for rc in b.runtime_classes] \
        + _namespaces(b, entities) \
        + _ml_namespaces_of(b, entities) \
        + (_ml_remediation_config_maps(b.ml_stacks, eso_lib.eso_owner(b.project, b.env), _project) if b.ml_stacks else []) \
        + (_ml_remediation_executor_objects(b, eso_lib.eso_owner(b.project, b.env), _project) if b.ml_stacks else []) \
        + (_ml_spare_manifests(b.ml_stacks, eso_lib.eso_owner(b.project, b.env), _project) if b.ml_stacks else []) \
        + [_place_on_primary(_render_config_map_manifest(cm, _ns, _project), _pt) for cm in b.config_maps] \
        + _projected_kubeconfig_manifests(b) \
        + [_workload_record(e, _project, b.release) for e in entities if e.runtime.type == "cluster" and e.kind != "tool"] \
        + _obs_agent_records(b, _project) \
        + [_render_managed_database_record(db, _project) for db in _dbs if db.runtime == "cluster"] \
        + [_render_managed_key_value_store_record(_render_key_value_store(kv, b), _project) for kv in b.key_value_stores if kv.runtime.type == "cluster"] \
        + ([_openbao(b).record] if b.openbao else []) \
        + [_place_on_primary(item, _pt) for item in _ingress(b, _ns)] \
        + [item for g in b.manifests for item in _raw_manifests(_manifest_group_resolved(g, b.models), _pt, _project, b.release)] \
        + es_lib.manifests(b, _pt, _database_credential_secrets(b)) \
        + (_query_component_objects(b) if _query_component(b) else []),
        b.env,
    )
}

# ---------------------------------------------------------------------------
# The entrypoint.
# ---------------------------------------------------------------------------

render = lambda bundle: Bundle -> any {
    _ok = _check_before(bundle.workloads)
    _requires_ok = _check_requires(bundle.workloads)
    _built_images_ok = _check_built_images(bundle.workloads)
    _config_secrets_ok = _check_config_secrets(bundle.workloads)
    _telemetry_ok = _check_telemetry(bundle)
    _slos_ok = _check_slos(bundle)
    _agent_telemetry_ok = _check_agent_telemetry(bundle)
    _kubeconfigs_ok = _check_projected_kubeconfigs(bundle)
    _entities = [_lower(w, bundle) for w in bundle.workloads]
    _pt = _primary_target(bundle)
    {
        "project": bundle.project
        "env": bundle.env
        "image_tag": bundle.image_tag
        # WHO APPLIES: "local" | "ephemeral" | null (a real env, reconciled
        # from a bundle). Projected unconditionally so the Go consumer reads
        # a stable key, and null is the meaningful default rather than a
        # missing one.
        "lifecycle": bundle.lifecycle if bundle.lifecycle else None
        # A preview instance (Bundle.preview): which env it copies and when it
        # expires. Absent for every other env.
        if bundle.preview:
            "preview": {"of": bundle.preview.of, "expires_at": bundle.preview.expires_at, "source": bundle.preview.source if bundle.preview.source else None}
        # The env's declared sleep (Bundle.sleep), which `forge env deploy`
        # converges on the control plane. Absent when undeclared, so the
        # setting is left as it is.
        if bundle.sleep:
            "sleep": {"enabled": bundle.sleep.enabled, "idle_seconds": _sleep_idle_seconds(bundle.sleep.idle)}
        # Test coverage of the env's Go builds (Bundle.tests), as declared:
        # forge computes the default (kcl/schema.k Tests), because it reads
        # forge.yaml's opt-in. Absent when the env declares nothing, so an
        # env that predates it renders exactly as before.
        if typeof(bundle.tests.coverage) == "bool" or typeof(bundle.tests.coverage_packages) == "list" or bundle.tests.coverage_in_persistent_env:
            "tests": {
                "coverage": bundle.tests.coverage if typeof(bundle.tests.coverage) == "bool" else None
                "coverage_packages": bundle.tests.coverage_packages if typeof(bundle.tests.coverage_packages) == "list" else None
                "coverage_in_persistent_env": bundle.tests.coverage_in_persistent_env if bundle.tests.coverage_in_persistent_env else None
            }
        # The env's PGO opt-in (Bundle.pgo), as declared. Absent when the env
        # declares none, so an env that predates it renders as before.
        if bundle.pgo:
            "pgo": {
                if typeof(bundle.pgo.enabled) == "bool":
                    "enabled": bundle.pgo.enabled
                "from_env": bundle.pgo.from_env
                "since": bundle.pgo.since
                "min_weight": bundle.pgo.min_weight
            }
        # WHO APPLIES, declared: "forge" for a real env forge applies (the
        # platform's own env), "flux" for one an in-cluster Flux forge installs
        # reconciles, else null. See Bundle.applier.
        "applier": bundle.applier if bundle.applier else None
        # "declared" keeps the deploy's checks off Secret objects
        # (Bundle.secret_checks). Absent otherwise, so an env that never set
        # it renders as before.
        if bundle.secret_checks == "declared":
            "secret_checks": bundle.secret_checks
        # "per_cluster" applies charts for different clusters at the same time
        # (Bundle.helm_chart_order). Absent otherwise, so an env that never
        # set it renders as before.
        if bundle.helm_chart_order == "per_cluster":
            "helm_chart_order": bundle.helm_chart_order
        # The self-hosted delivery of an `applier = "flux"` env, resolved
        # (_render_flux_delivery). Absent for every other env.
        if bundle.applier == "flux":
            "flux_delivery": _render_flux_delivery(bundle)
        # WHICH DELIVERY UNITS THE HUB CONVERGES. The key appears only when the
        # Bundle declares it, and an empty list IS a declaration (the hub
        # converges none): absent keeps forge's inference, [] ends it.
        if bundle.hub_converges != Undefined:
            "hub_converges": bundle.hub_converges
        "clusters": [_render_cluster(c) for c in bundle.clusters]
        if _pt:
            "cluster_target": _render_cluster_target(_pt)
        # The declarations forge mints a Secret for. A projected one is only
        # manifests (_projected_kubeconfig_manifests), so it is not listed.
        "kubeconfig_secrets": [_render_kubeconfig_secret(k) for k in bundle.kubeconfig_secrets if k.credential != "projected"]
        "connected_clusters": bundle.connected_clusters if bundle.connected_clusters else None
        "network_policy": {
            "egress_ports": bundle.network_policy.egress_ports
            # The node agent is the env's collector: the telemetry allow
            # follows it unless the author named another.
            "telemetry_namespace": bundle.network_policy.telemetry_namespace or (bundle.observability.agent.namespace if _obs_on(bundle) and bundle.observability.destination and len(_cluster_targets(_obs_workloads(bundle.workloads, bundle.ml_stacks, bundle.observability))) > 0 else "")
            "ingress_namespace": bundle.network_policy.ingress_namespace
            if bundle.network_policy.database_operator_namespace != Undefined:
                "database_operator_namespace": bundle.network_policy.database_operator_namespace
        } if bundle.network_policy else None
        "workloads": _entities
        "release_manifest_consumers": [{
            "name": g.name
            "cluster": g.cluster or (_pt.cluster if _pt else "")
            "release_inputs": _manifest_group_resolved(g, bundle.models).release_inputs
            if g.release_dependencies is not Undefined:
                "release_dependencies": g.release_dependencies
        } for g in bundle.manifests if _manifests_owner(g) and g.release_inputs]
        # Every group that owns its objects (_manifests_owner), release_inputs or
        # not: the placement inventory's raw-manifest half. A group with
        # controllers becomes placement items; one without is inventory only.
        "manifest_owners": [{
            "name": _manifests_owner(g)
            "cluster": g.cluster or (_pt.cluster if _pt else "")
        } for g in bundle.manifests if _manifests_owner(g)]
        if bundle.observability:
            "observability": _render_observability(bundle)
        # The mobile apps (forge.ClientApp) declared on Bundle.client_apps,
        # merged with the legacy list, whether or not observability is
        # declared or on. An env that declares apps only on
        # Observability.client_apps renders exactly as it always did: its apps
        # are under `observability`, and the Go side reads both lists.
        if bundle.client_apps:
            "client_apps": [_render_client_app(a) for a in _all_client_apps(bundle)]
        # Every forge.Telemetry, resolved against where it attaches
        # (_render_telemetry): what pkg/telemetry decodes into Targets. The key
        # appears only when one is declared, so an env without renders as
        # before.
        if _render_telemetry(bundle):
            "telemetry": _render_telemetry(bundle)
        # Each cluster telemetry target no node agent collects
        # (_uncollected_telemetry), which forge env render warns for. Absent
        # when there is none, so an env without renders as before.
        if _uncollected_telemetry(bundle):
            "uncollected_telemetry": _uncollected_telemetry(bundle)
        # The declared forge.NodeAgents' placements, {cluster,
        # connected_cluster}: forge env render binds each cluster to its
        # connected cluster for the deploy, as it does a workload's target.
        # Absent when none is declared, so an env without renders as before.
        if bundle.observability and bundle.observability.node_agents:
            "node_agents": [{
                "cluster": a.target.cluster
                "connected_cluster": a.target.connected_cluster or None
            } for a in bundle.observability.node_agents]
        # The NodeAgents that change nothing (_noop_node_agents), which
        # forge env render warns for. Absent when there is none.
        if _noop_node_agents(bundle):
            "noop_node_agents": _noop_node_agents(bundle)
        # Each agent cluster's Kubernetes inventory, as its agent record
        # carries it, which forge env render checks for declarations that
        # ship nothing (pkg/deploy KubernetesInventory.Warnings). Absent when
        # no inventory applies, so an env without renders as before.
        if _k8s_inventory_records(bundle):
            "kubernetes_inventories": _k8s_inventory_records(bundle)
        # The declared ML stacks (kcl/ml.k MLStack documents the shape), for
        # tools that read the stack and its decisions without parsing KCL.
        # Absent when none is declared, so an env without renders as before.
        if bundle.ml_stacks:
            "ml_stacks": _ml_render(bundle.ml_stacks, _obs_on(bundle))
        # The declared remediation policies (kcl/ml.k Remediation), one per
        # stack that declares one. Absent when none, so an env without
        # renders as before.
        if _ml_remediation_render(bundle.ml_stacks):
            "ml_remediation": _ml_remediation_render(bundle.ml_stacks)
        # The policies whose executor names no image, so none renders
        # (_ml_remediation_no_executor): forge env render and env deploy warn
        # for each. Absent when there is none.
        if _ml_remediation_no_executor(bundle.ml_stacks, bool(_ml_cp_url(bundle))):
            "ml_remediation_no_executor": _ml_remediation_no_executor(bundle.ml_stacks, bool(_ml_cp_url(bundle)))
        # The declared hot spares (kcl/ml.k Spares), one per forge.Spares.
        # Absent when none, so an env without renders as before.
        if _ml_spares_render(bundle.ml_stacks):
            "ml_spares": _ml_spares_render(bundle.ml_stacks)
        # The declared models (kcl/ml.k Model), which every release cut
        # records by digest. Absent when none, so an env without renders as before.
        if bundle.models:
            "models": _ml_models_render(bundle.models)
        # The declared eval suites (kcl/eval.k), for `forge ml eval`. Absent
        # when none is declared, so an env without renders as before.
        if bundle.evals:
            "evals": _eval_render(bundle.evals)
        # The env's own collector, which pulls its cluster targets instead of
        # forge's node agent: the peer the targets' NetworkPolicy rules admit
        # (internal/cluster/telemetry.go). Only beside declared telemetry.
        if _render_telemetry(bundle) and bundle.observability and bundle.observability.telemetry_collector:
            "telemetry_collector": {
                "namespace": bundle.observability.telemetry_collector.namespace
                "pod_labels": bundle.observability.telemetry_collector.pod_labels
            }
        # The resolved delivery policy, every control spelled out, only when the
        # env declares one. Go records it in the release shape unless it is all
        # defaults.
        # The env's enabled SLOs (_render_slos): Go records them in the
        # release shape and derives their burn-rate alerts. Absent when none,
        # so an env without renders as before.
        if _render_slos(bundle):
            "slos": _render_slos(bundle)
        if bundle.delivery_policy:
            "delivery_policy": _render_delivery_policy(bundle.delivery_policy, bool(bundle.control_plane))
        # How the env's data may be read (forge db query, the storage
        # browser), resolved: the declaration, else what the lifecycle
        # implies. Present only when it is not "audited" for both, the
        # default of an env with no lifecycle: absence means audited, never
        # open, so a real env's render is unchanged.
        if _render_data_access(bundle.data_access, bundle.lifecycle or "") or _query_component(bundle):
            "data_access": _render_data_access_with_component(bundle)
        # The forge query component's members, for `forge db query` to find
        # the caller's. Where it runs is data_access.component.
        if _query_component(bundle):
            "query_component": _render_query_members(bundle)
        # The env's admin actions policy and per-action overrides, only when it
        # enables them: absence is the off switch, so an env that never opts
        # in renders as before. Go joins it with the release's admin-action
        # manifest and records it in the release shape.
        if _render_admin_actions(bundle.admin_actions):
            "admin_actions": _render_admin_actions(bundle.admin_actions)
        # The env's uptime checks, resolved: declared ones plus the ones forge
        # derives for a hosted env. Go records them in the release shape.
        if _render_uptime_checks(bundle):
            "uptime_checks": _render_uptime_checks(bundle)
        # The access gate of each protected hosted workload and frontend,
        # resolved: the declared forge.Protection, else the preview default.
        # Go records it in the release shape. Absent when every binding is
        # public, so an env that declares none renders as before.
        if _render_protection(bundle):
            "protection": _render_protection(bundle)
        # The env's status page, resolved against those checks. Go records it
        # in the release shape. Whether it is public is control-plane state.
        if bundle.status_page:
            "status_page": _render_status_page(bundle)
        # Which platform events may reach Reliant automations, per scope
        # (forge.AgentEvents). Go records it in the release shape. Absent
        # when nothing declares one: every event is eligible.
        if _render_agent_events(bundle):
            "agent_events": _render_agent_events(bundle)
        # The release-health policy, resolved, only when the env declares one.
        # Go records it in the release shape unless it is all defaults.
        if bundle.release_health:
            "release_health": _render_release_health(bundle.release_health)
        # The env's managed identity as DECLARED, with the applications and
        # consumers derived and the deliveries listed. It is release.Shape's
        # `identity` in the shape's own vocabulary. ONE identity, however it
        # is spelled (Bundle.identity, or a one-entry Bundle.identities), is
        # `identity`, exactly as it always rendered, so every control plane
        # keeps reading it; SEVERAL are `identities` (release.Shape.Identities),
        # in declaration order, and `identity` is absent.
        if len(_idns(bundle)) == 1:
            "identity": _render_identity(bundle, _idns(bundle)[0])
        if len(_idns(bundle)) > 1:
            "identities": [_render_identity(bundle, id) for id in _idns(bundle)]
        "infra": [_render_host_infra(i, bundle) for i in bundle.infra]
        "frontends": [_render_frontend(f, bundle) for f in bundle.frontends]
        "databases": [_render_database(db, bundle) for db in bundle.databases]
        # The env's buckets forge manages, as the ManagedBucket the hosted
        # provider publishes. A MinIO bucket is already a compose workload and
        # a BucketOnS3 is not forge's, so neither is an entry.
        if any b in bundle.buckets { b.runtime.type == "hosted" }:
            "buckets": [_render_bucket(b) for b in bundle.buckets if b.runtime.type == "hosted"]
        # EVERY bucket the env declares, whatever its runtime, in the release
        # shape's vocabulary (release.ShapeBucket): what the control plane's
        # storage browser lists. Names and where an unmanaged bucket is;
        # never a credential.
        if bundle.buckets:
            "declared_buckets": [_render_declared_bucket(b) for b in bundle.buckets]
        # The env's mail senders Reliant Cloud delivers, as the
        # ManagedEmail the hosted provider publishes. An Email on an SMTP
        # server or the env's Mailpit reaches its workloads as literals, so
        # neither is an entry.
        if any e in bundle.emails { _email_rt(e) == "hosted" }:
            "emails": [_render_email(e) for e in bundle.emails if _email_rt(e) == "hosted"]
        # The env's key-value stores forge renders or the platform runs, as
        # the ManagedKeyValueStore each is: present only when there is one,
        # so an env without renders as before.
        if any s in bundle.key_value_stores { s.runtime.type in ["cluster", "hosted"] }:
            "key_value_stores": [_render_key_value_store(s, bundle) for s in bundle.key_value_stores if s.runtime.type in ["cluster", "hosted"]]
        if bundle.external_databases:
            "external_databases": [_render_external_database(x, bundle) for x in bundle.external_databases]
        # The APIs the project serves (forge.API): present only when declared,
        # so an env without one renders as before. Go derives the proto API of
        # a project that declares none, and checks an OpenAPI spec's version.
        if bundle.apis:
            "apis": [{k: _v for k, _v in {
                "name": a.name
                "kind": a.kind
                "spec": _repo_rel_path(a.spec)
                "base_path": a.base_path
                "database": a.database
            } if _v} for a in bundle.apis]
        # Databases declared for their schema only (forge.Database): present
        # only when declared, so an env without one renders as before.
        if bundle.schema_only_databases:
            "schema_only_databases": [_render_schema_only_database(d) for d in bundle.schema_only_databases]
        # The migration steps `forge env deploy` runs before any workload.
        # Present only when declared, so an env without one renders as before.
        if bundle.migration_steps:
            "migration_steps": [{
                "database": st.database
                "database_url": st.database_url
                "gate": st.gate
                "timeout_seconds": st.timeout_seconds
            } for st in bundle.migration_steps]
        "config_maps": [_render_config_map(cm) for cm in bundle.config_maps]
        "gateways": [_render_gateway(g) for g in _gateways_rendered(bundle)]
        "http_routes": [_render_http_route(r) for r in bundle.http_routes]
        "grpc_routes": [_render_grpc_route(r) for r in bundle.grpc_routes]
        "runtime_classes": [_render_runtime_class(rc) for rc in bundle.runtime_classes]
        # Platform deps (helm-as-a-RENDERER): the CLI expands each via `helm
        # template --skip-crds` and folds the result into the apply stream,
        # selected by `--target <name>`. Not in `manifests`.
        "helm_charts": [_render_helm_chart(h) for h in _all_helm_charts(bundle) if h.delivery != "bundle"] \
            + [_render_helm_chart(x.chart) | {"labels": _ml_chart_labels(x, bundle)} for x in _ml_install_charts(bundle.ml_stacks) if x.chart.delivery != "bundle"]
        # Bring-your-own YAML, rendered Go-side at extract time and shipped in
        # the bundle (internal/cluster/byo_yaml.go). Keys appear only when
        # declared, so an env with neither renders exactly as before.
        if [h for h in bundle.helm_charts if h.delivery == "bundle"] or [x for x in _ml_install_charts(bundle.ml_stacks) if x.chart.delivery == "bundle"]:
            "bundled_charts": [_render_helm_chart(h) for h in bundle.helm_charts if h.delivery == "bundle"] \
                + [_render_ml_chart(x, bundle) for x in _ml_install_charts(bundle.ml_stacks) if x.chart.delivery == "bundle"]
        if bundle.generated:
            "generated": [{
                "name": g.name
                "command": g.command
                "dir": g.dir if g.dir else None
                "cluster": g.cluster if g.cluster else None
                "namespace": g.namespace if g.namespace else None
            } for g in bundle.generated]
        # Declared external PREREQUISITES forge does NOT create: a render-time
        # checklist, and the preflight BLOCK on a required-but-absent Secret.
        "required_secrets": [_render_external_secret(s) for s in bundle.required_secrets + _database_credential_secrets(bundle)] + (_openbao(bundle).required if bundle.openbao else [])
        "required_dns": [_render_dns_record(r) for r in bundle.required_dns]
        "external_secrets_operators": [_render_eso(e) for e in bundle.external_secrets_operators]
        # Where the values the store needs to start live (forge.GCPSecretManager
        # or forge.OutOfBand). A declaration; `forge secret import --to-bootstrap`
        # reads it for the project.
        if bundle.bootstrap_source:
            "bootstrap_source": _render_bootstrap_source(bundle.bootstrap_source)
        # The resolved secret store (forge.OpenBao): where it is and how a client
        # logs in. A declaration only; no value.
        if bundle.openbao:
            "openbao": _openbao(bundle).block
        "control_plane_secrets": [_render_control_plane_secret(s, bundle) for s in _cps_all(_obs_workloads(bundle.workloads, bundle.ml_stacks, bundle.observability), bundle.observability, _cps_decl(bundle.workloads, _idns(bundle), bundle.env, bundle.project, bundle.control_plane_secrets + _ml_remediation_cps(bundle.ml_stacks) + _admin_cps(bundle.workloads, bundle.admin_actions)))]
        # WHERE secret values come from. A declaration only: no secret VALUE
        # ever enters this output.
        if bundle.secret_provider:
            "secret_provider": _render_secret_provider(bundle)
        # Explicitly-placed Secrets, placement RESOLVED here (own
        # cluster/namespace, else the primary target's) so the CLI applies
        # each exactly where it says. A `from = "file"` key carries only the
        # store KEY; its value is resolved CLI-side.
        "rendered_secrets": [{
            "name": s.name
            "keys": s.keys
            "cluster": s.cluster or _pt.cluster
            "namespace": s.namespace or (_pt.namespace if _pt else None)
        } for s in bundle.rendered_secrets]
        # The control plane this env talks to: endpoint + the env var NAME
        # its credential is read from. Declaration only.
        if bundle.control_plane:
            "control_plane": bundle.control_plane
        # TYPED OVERRIDES of forge's own rendered objects, carried OUT of KCL
        # for the Go half to apply. They are not applied here and cannot be:
        # the objects most worth overriding (Deployment, Service) do not exist
        # in `manifests` yet — forge's Workload records expand into them in Go,
        # after this render. So KCL's job is to type the surface, check the key
        # grammar and hand the patches on; `internal/cluster` resolves each key
        # against the EXPANDED stream and merges.
        "overrides": bundle.overrides
        # The delivery units and their order, for the bundle's trees. Keys
        # appear only when declared, so an env without units renders as before.
        if bundle.delivery_units:
            "delivery_units": [{"name": u.name, "after": u.after if u.after != Undefined else None} for u in bundle.delivery_units]
        # The pre-rollout StatefulSet volume-resize Job's tuning; the key
        # appears only when declared. The Job itself is rendered by Go.
        if bundle.statefulset_resize:
            "statefulset_resize": {
                "image": bundle.statefulset_resize.image
                "release_owner": bundle.statefulset_resize.release_owner
                "disabled": bundle.statefulset_resize.disabled
            }
        # The secret roller's tuning; the key appears only when declared. The
        # CronJob itself is rendered by Go, beside the followed ExternalSecrets.
        if bundle.secret_roller:
            "secret_roller": {
                "image": bundle.secret_roller.image
                "schedule": bundle.secret_roller.schedule
                "release_owner": bundle.secret_roller.release_owner
                "disabled": bundle.secret_roller.disabled
            }
        "manifests": _manifests(bundle, _entities)
    }
}

# ---------------------------------------------------------------------------
# Projections of the declarations the lowering does not transform. Each
# returns a fully-populated dict so the Go consumer sees stable keys.
# ---------------------------------------------------------------------------

# A host MinIO's buckets: those the env declares on it (BucketOnMinIO
# {infra = <its name>}).
_host_minio_buckets = lambda d: HostInfra, bundle: Bundle -> [Bucket] {
    [b for b in bundle.buckets if b.runtime.type == "minio" and b.runtime.infra == d.name]
}

# The browser origins a host MinIO allows: the union of its buckets'
# cors_origins, any origin when none declares one — forge.minio_workload's
# rule, so a bucket behaves the same on either MinIO.
_host_minio_cors = lambda d: HostInfra, bundle: Bundle -> str {
    _origins = sorted({o: 0 for b in _host_minio_buckets(d, bundle) for o in b.cors_origins})
    "*" if not _origins or "*" in _origins else ",".join(_origins)
}

# The env's secret provider as rendered. A forge.FileSecrets beside a host
# MinIO also `generate`s that MinIO's root credentials, under the keys
# _minio_root_secrets names: hex, because an access key travels inside the
# SigV4 Credential header, where a base64 '/' would split it. Likewise the
# password of each forge.OnCluster key-value store forge mints
# (_kvs_password_secret), hex so it needs no escaping in its redis:// URL.
# A spec the author declared for the same key wins. Each added spec is the env
# document's GenerateSpec shape (bytes, encoding) and nothing more. The
# declared provider is merged into, not rebuilt: every field it carries
# renders as declared, and only `generate` gains entries.
_render_secret_provider = lambda bundle: Bundle -> any {
    _sp = bundle.secret_provider
    _keys = [k for i in bundle.infra if i.engine == "minio" for k in [_minio_root_secrets(i.name).user, _minio_root_secrets(i.name).password]] if _sp.type == "file" else []
    _minio_gen = {k: {"bytes": 16 if k.endswith("_ROOT_USER") else 32, "encoding": "hex"} for k in _keys if k not in (_sp.generate or {})}
    _kvs_gen = {_kvs_password_secret(s.name): {"bytes": 24, "encoding": "hex"} for s in bundle.key_value_stores if _kvs_minted(s, _sp, bundle.required_secrets) and _kvs_password_secret(s.name) not in (_sp.generate or {})}
    _gen = _minio_gen | _kvs_gen
    _sp if not _gen else {k: v for k, v in _sp if k != "generate"} | {"generate": _gen | (_sp.generate or {})}
}

_render_host_infra = lambda d: HostInfra, bundle: Bundle -> any {
    {
        "name": d.name
        "engine": d.engine
        "port": d.port
        "database": d.database
        "user": d.user
        "password": d.password
        "data_dir": d.data_dir if d.data_dir else None
        "version": d.version if d.version else None
        # engine = "zitadel" only: where the dev IdP keeps its state, and the
        # declarative bootstrap it converges to. Projected unconditionally:
        # this lambda is a whitelist, so a field omitted here never reaches
        # the consumer however correctly the env declares it.
        "idp_database": d.idp_database
        "idp_database_port": d.idp_database_port if d.idp_database_port else None
        "idp_masterkey": d.idp_masterkey
        "idp_steps_file": d.idp_steps_file
        "idp_pat_path": d.idp_pat_path
        # engine = "nats" / "temporal" only, projected for the same reason.
        "nats_monitor_port": d.nats_monitor_port if d.nats_monitor_port else None
        "temporal_namespaces": d.temporal_namespaces if d.temporal_namespaces else None
        "temporal_ui_port": d.temporal_ui_port if d.temporal_ui_port else None
        # Only when declared, so an env without it renders as before.
        if d.temporal_metrics_port:
            "temporal_metrics_port": d.temporal_metrics_port
        # engine = "minio" only, and only then, so every other engine renders
        # as before. The buckets come from Bundle.buckets; the credentials are
        # the secret-store KEYS forge generates them under, never values.
        if d.engine == "minio":
            "minio_console_port": d.minio_console_port if d.minio_console_port else None
            "minio_region": _host_minio_region(d)
            "minio_buckets": [{"name": b.name, "public_read": b.public_read} for b in _host_minio_buckets(d, bundle)]
            "minio_cors_allow_origin": _host_minio_cors(d, bundle)
            "minio_root_user_secret": _minio_root_secrets(d.name).user
            "minio_root_password_secret": _minio_root_secrets(d.name).password
    }
}

# Build union render. One branch per discriminator value, each a
# fully-populated dict (WorkloadEntity.Build). null = forge builds nothing.
_render_build = lambda b: any -> any {
    (_render_go_build(b) if b.type == "go" else \
        (_render_docker_build(b) if b.type == "docker" else \
        (_render_shell_build(b) if b.type == "shell" else _render_remote_build(b)))) if b else None
}

_render_cluster_target = lambda ct: ClusterTarget -> any {
    {
        "cluster": ct.cluster
        "namespace": ct.namespace
        "connected_cluster": ct.connected_cluster if ct.connected_cluster else None
        "domain": ct.domain if ct.domain else None
        "platform": ct.platform if ct.platform else None
        "image_pull_secrets": ct.image_pull_secrets if ct.image_pull_secrets else []
    }
}

# ---------------------------------------------------------------------------
# Frontends. The runtime is PER FRONTEND (ADR 0002 §6): an OnHosted frontend
# is published to the control plane, which writes its config.js and resolves
# its references; every other frontend's references are resolved here.
# ---------------------------------------------------------------------------

_frontend_hosted = lambda f: Frontend -> bool {
    bool(f.runtime and f.runtime.type == "hosted")
}

# The frontend's static output dir: declared, else the type's convention
# (a Next.js static export writes out/, Vite and Expo web write dist/).
_public_dir = lambda f: Frontend -> str {
    f.public_dir if f.public_dir else ("out" if f.type == "nextjs" else "dist")
}

# The build's content-hashed asset directory, relative to public_dir:
# declared, else the type's convention. "" for a build with none (rn).
_asset_dir = lambda f: Frontend -> str {
    f.asset_dir if f.asset_dir else ({"vite": "assets", "nextjs": "_next/static"}[f.type] if f.type in ["vite", "nextjs"] else "")
}

# The production build shape of each frontend the PROJECT declares, by name:
# "static" | "standalone" | "server" — read from the frontend's own
# next.config (a Vite or Expo build is always "static").
#
# WHY IT IS AN OPTION AND NOT A Frontend FIELD. Whether the build is a static
# export is a fact about the frontend's CODE — its next.config, its routes —
# and it is the same in every env, because one build is promoted through all
# of them. forge.yaml already declares it, and it is what generates the
# next.config and the Dockerfile. A per-env KCL field would be a second
# declaration of that fact, free to disagree with the first in exactly the
# env nobody is looking at. So forge projects the one declaration into every
# render it drives (`-D frontend_outputs='{"web":"standalone"}'`, bound by
# internal/cli renderKCLRaw), and the env states only where the build goes.
#
# Unbound — a plain `kcl run`, or a frontend forge.yaml does not declare (a
# cross-repo `source` frontend) — reads as "": unknown, and nothing is refused
# on a guess.
_frontend_outputs = lambda -> {str:str} {
    _raw = option("frontend_outputs") or ""
    json.decode(_raw) if _raw else {}
}

# The runtimes that SERVE FILES: each publishes the frontend's public_dir and
# runs nothing behind it.
_STATIC_FRONTEND_RUNTIMES = {
    "hosted" = "forge.OnHosted"
    "bucket" = "forge.OnBucket"
    "firebase" = "forge.OnFirebase"
}

# A frontend bound to a static runtime whose build is NOT a static export.
#
# Without this the binding renders, deploys and builds green: `npm run build`
# produces a Node server under .next-prod/, nothing writes public_dir, and the
# failure arrives at publish time as a missing directory — or, for a project
# that once exported, as a stale out/ shipped as the new release. Refused HERE
# because render is where the author is still looking at the binding, and the
# fix is either one forge.yaml line plus a page migration, or a different
# binding — both named.
_not_static_export = lambda f: Frontend -> [str] {
    _t = f.runtime.type
    _outs = _frontend_outputs()
    _out = _outs[f.name] if f.name in _outs else ""
    _env = option("env") or ""
    _where = " in env '${_env}'" if _env else ""
    _dir = f.path if f.path else "frontends/${f.name}"
    [
        "output '${_out}': its production build is not a static export. its next.config builds `output: ${_out}` for frontend '${f.name}' — a Node.js server — and ${_STATIC_FRONTEND_RUNTIMES[_t]} serves only the files a static export writes to public_dir '${_public_dir(f)}', so${_where} nothing would be published. Fix: make the production build in frontends/${f.name}'s next.config a static export (`output: \"export\"`) and migrate what a static export cannot serve — `forge lint --static-export` lists each construct with its file:line and fix — or bind '${f.name}' elsewhere${_where}: a Next.js server is a process, so it ships as a workload (fw.Workload with build = forge.DockerBuild {dockerfile = \"${_dir}/Dockerfile\"})"
    ] if _t in _STATIC_FRONTEND_RUNTIMES and _out and _out != "static" else []
}

# What a frontend's runtime cannot honour, and why. OnHost and OnHosted are
# the workload schemas, so they carry workload-only fields a frontend has no
# use for: a declared one is REFUSED, naming it, rather than silently ignored.
# The static build facts are refused where nothing consumes them.
_frontend_violations = lambda f: Frontend -> [str] {
    _rt = f.runtime
    _t = _rt.type
    _host = _t == "host"
    (["runner '${_rt.runner}': a frontend's dev server is `<dev_runner> dev`; set Frontend.dev_runner, not OnHost.runner"] if _host and _rt.runner != "go-run" else []) \
        + (["startup_after: only host workloads declare startup dependencies; frontends can be dependency targets"] if _host and _rt.startup_after else []) \
        + (["air_config: a frontend's dev server has no air config"] if _host and _rt.air_config else []) \
        + (["working_dir: a frontend's dev server runs in its own path"] if _host and _rt.working_dir else []) \
        + (["listen_ports: a frontend's dev server binds Frontend.port; set that"] if _host and _rt.listen_ports is not Undefined else []) \
        + (["delve_port: a frontend's dev server is not a Go process"] if _host and _rt.delve_port != 2345 else []) \
        + (["build_variants: a frontend has one build"] if _t == "build-only" and _rt.build_variants else []) \
        + (["fixtures: a build-only frontend serves no config.js of its own; its output is assembled into another frontend's site, so declare fixtures on that frontend"] if _t == "build-only" and f.fixtures else []) \
        + (["bundle: the dev server assembles nothing; bundle dirs are assembled into a PUBLISHED site"] if _host and f.bundle else []) \
        + (["cache_control: forge sets Cache-Control only where it publishes the build itself (forge.OnBucket object headers, forge.OnFirebase firebase.json headers); ${'the platform sets the headers' if _t == 'hosted' else 'nothing here serves the build'}"] \
            if f.cache_control and _t not in ["bucket", "firebase"] else []) \
        + (["image: nothing here pushes a registry artifact — ${'your bucket serves the build' if _t == 'bucket' else ('your Firebase site serves it' if _t == 'firebase' else ('the dev server serves it' if _host else 'the build is not published'))}"] \
            if f.image and _t != "hosted" else []) \
        + (["image is REQUIRED on forge.OnHosted: the site release is pushed to a registry, and the registry is part of the reference (e.g. image = \"ghcr.io/<owner>/${f.name}\"). forge appends the platform's own static.v1 layout to it. There is no env-level registry"] \
            if _t == "hosted" and not f.image else []) \
        + (["markdown_negotiation: only the Reliant Cloud origin (forge.OnHosted) varies a page on the Accept header; ${'a bucket serves one object per URL' if _t == 'bucket' else ('Firebase serves one file per URL' if _t == 'firebase' else ('the dev server serves the HTML page' if _host else 'the build is not served here'))}. Bind '${f.name}' to forge.OnHosted in this env, or drop markdown_negotiation (the .md twins are still files at their own URLs)"] \
            if f.markdown_negotiation and _t != "hosted" else []) \
        + _not_static_export(f) \
        # A BARE image is accepted on forge.OnHosted, exactly as it is on a
        # hosted workload (ADR-0003 F1, _check_image_names_registry): forge
        # resolves it against the base the env DECLARES
        # (<registry_host>/<org>/<project>) and appends the
        # platform's static.v1 layout to the result. The image is still
        # REQUIRED — the release is pushed to a registry and keyed by its
        # repository — but its host is the platform's to supply.
}

# A frontend's runtime_config as declared, with the browser opt-out applied:
# when browser telemetry is off the SDK's ingest path is forced to "off", any
# OTEL_REPLAY to "false" and any ANALYTICS_MODE to "off", over anything the
# author set, because the opt-out is the author's explicit word.
_runtime_config_declared = lambda f: Frontend, bundle: Bundle -> {str:str | WorkloadURL} {
    # What forge derives from the frontend's own declarations comes FIRST, so
    # an author's runtime_config entry for the same key always wins.
    _merged = _telemetry_runtime_config(f, bundle) | _skew_runtime_config(f, bundle) | _env_scoped_runtime_config(f) | f.runtime_config | _fixtures_runtime_config(f)
    (_merged | {OTEL_ENDPOINT = "off"} | ({OTEL_REPLAY = "false"} if "OTEL_REPLAY" in _merged else {}) \
        | ({ANALYTICS_MODE = "off"} if "ANALYTICS_MODE" in _merged else {})) \
        if _obs_browser_off(bundle) else _merged
}

# A frontend's `fixtures` (kcl/schema.k Fixtures) as runtime config keys.
# Two flat string keys, like every other key forge derives, because the
# document is a flat {str: str} map on every runtime: a hosted StaticSite
# spec carries each value as a literal, and config.js assigns them to
# window.__FORGE_CONFIG__ unparsed.
#
#   FIXTURES_SCENARIO   the scenario name; its presence is what turns
#                       fixtures on
#   FIXTURES_READ_ONLY  always rendered, "true" unless read_only = False.
#                       The browser keeps writes refused unless it reads
#                       exactly "false", so a missing key fails closed too.
#
# Merged LAST in _runtime_config_declared: the schema refuses a
# runtime_config entry for either key beside `fixtures`, so nothing can
# shadow them, and they are the same on every runtime (OnHosted publishes
# them in the spec, every other runtime writes them into config.js).
_fixtures_runtime_config = lambda f: Frontend -> {str:str} {
    _x = f.fixtures
    {FIXTURES_SCENARIO = _x.scenario, FIXTURES_READ_ONLY = "true" if _x.read_only else "false"} if _x else {}
}

# The keys whose value differs per environment that a web frontend's
# generated src/lib/otel_gen.ts reads, and that a frontend may also declare
# through its typed `config` block or a build variable in `env_vars`:
#
#   OTEL_ENDPOINT   config.otel_endpoint, or {NEXT_PUBLIC_,VITE_}OTEL_ENDPOINT
#   ENVIRONMENT     config.environment, or {NEXT_PUBLIC_,VITE_}ENVIRONMENT
#   OTEL_REPLAY     {NEXT_PUBLIC_,VITE_}OTEL_REPLAY (deprecated: a frontend
#                   that sets telemetry.replay gets OTEL_REPLAY from
#                   _telemetry_runtime_config, and the build variable is not
#                   carried over it)
#
# otel_gen.ts reads these from the runtime config first (a build variable is
# only its deprecated fallback): a build variable is baked into the bundle and
# follows that build into every environment it is promoted to. So each
# declaration is carried into the runtime config too (the build variable still
# renders, for code that reads it). An env_vars literal outranks `config`, as
# it does for the build variable; a secret or config-map entry is never
# carried, because config.js is public. React Native has no runtime config
# document, so it gets nothing.
#
# A HOSTED frontend gets OTEL_ENDPOINT alone. Its document is written by the
# control plane, which sets ENVIRONMENT to the environment it actually serves;
# a literal published in the StaticSite spec would override that (and a fixed
# OTEL_REPLAY carried from a build variable would apply that build's replay
# choice wherever the spec lands), so those stay out of the spec. A hosted
# frontend switches replay on per env with telemetry.replay instead. The
# ingest path is the author's explicit choice for that environment, and the
# spec already carries an author's runtime_config the same way.
_env_scoped_runtime_config = lambda f: Frontend -> {str:str} {
    _c = f.config
    _endpoint = _build_var_literal(f, "OTEL_ENDPOINT", _c.otel_endpoint if _c and _c.otel_endpoint else None)
    _environment = _build_var_literal(f, "ENVIRONMENT", _c.environment if _c and _c.environment else None)
    _replay = _build_var_literal(f, "OTEL_REPLAY", None)
    _hosted = _frontend_hosted(f)
    {} if f.type not in ["nextjs", "vite"] else \
        ({OTEL_ENDPOINT = _endpoint} if _endpoint is not None else {}) \
        | ({ENVIRONMENT = _environment} if _environment is not None and not _hosted else {}) \
        | ({OTEL_REPLAY = _replay} if _replay is not None and not _hosted and not _frontend_replay_on(f) else {})
}

# The value of the last env_vars entry that sets the frontend's build variable
# for `key` to a literal, else `fallback`.
_build_var_literal = lambda f: Frontend, key: str, fallback: any -> any {
    _name = ("NEXT_PUBLIC_" if f.type == "nextjs" else "VITE_") + key
    _vals = [e.value for e in f.env_vars if e.name == _name and e.value is not None and e.value is not Undefined]
    _vals[-1] if _vals else fallback
}

# The ingest path the platform answers on a hosted site's own origin.
_HOSTED_OTEL_PATH = "/_otel"

# True when the author already decided where this frontend's telemetry goes:
# a runtime_config entry, the typed config's otel_endpoint, or the build
# variable. The runtime config outranks the build variable in the browser, so
# deriving a default over any of these would override the author.
_otel_endpoint_declared = lambda f: Frontend -> bool {
    "OTEL_ENDPOINT" in f.runtime_config or bool(f.config and f.config.otel_endpoint) \
        or any e in f.env_vars { e.name == _otel_endpoint_var(f) }
}

# The runtime config keys derived from `telemetry` and from where the
# frontend runs. They reach the browser as window.__FORGE_CONFIG__ (a hosted
# frontend's through the StaticSite spec, which the control plane writes), so
# one build promotes across envs and each env sets its own.
#
#   OTEL_ENDPOINT        a hosted frontend defaults to the platform's /_otel
#                        unless the author named one (or browser telemetry is
#                        off, which _runtime_config_declared handles)
#   CONSOLE_CAPTURE      "false" only; unset means capture
#   OTEL_REPLAY          "true" when telemetry.replay is on and browser
#                        telemetry is not off; unset means off. Hosted too:
#                        it is this frontend's choice in this env, which is
#                        what the platform reads back live.
#   REPLAY_SAMPLE_RATE   only when it is not every session
#   PAGE_VIEWS           "false" only; unset means page_viewed events
#   IDENTIFY_USER        "false" only; unset means the signed-in user is stamped
#   RPC_FORENSICS        "false" only; unset means a failed RPC's span carries
#                        its redacted request shape
#   ANALYTICS_MODE       telemetry.analytics.mode capped at the env's
#                        Observability.analytics.mode, only when it is not
#                        the default "identified" and browser telemetry is
#                        not off; unset means identified
_telemetry_runtime_config = lambda f: Frontend, bundle: Bundle -> {str:str} {
    _t = f.telemetry
    _analytics_mode = _capped_analytics_mode(_t.analytics.mode if _t and _t.analytics else "identified", _env_analytics_mode(bundle))
    assert not _frontend_replay_on(f) or not _frontend_hosted(f) or bundle.observability, \
        "Frontend '${f.name}' sets telemetry.replay = True, but this environment declares no `observability`: the platform keeps replay events only for an env whose observability policy opts in to replay. Declare `observability = forge.Observability {...}` in this env (telemetry.replay then opts it in)."
    ({OTEL_ENDPOINT = _HOSTED_OTEL_PATH} if _frontend_hosted(f) and not _otel_endpoint_declared(f) and not _obs_browser_off(bundle) else {}) \
        | ({CONSOLE_CAPTURE = "false"} if _t and not _t.console_capture else {}) \
        | ({OTEL_REPLAY = "true"} if _frontend_replay_on(f) and not _obs_browser_off(bundle) else {}) \
        | ({REPLAY_SAMPLE_RATE = str(_t.replay_sample_rate)} if _t and _t.replay_sample_rate != 1.0 else {}) \
        | ({PAGE_VIEWS = "false"} if _t and not _t.page_views else {}) \
        | ({IDENTIFY_USER = "false"} if _t and not _t.identify_user else {}) \
        | ({RPC_FORENSICS = "false"} if _t and not _t.rpc_forensics else {}) \
        | ({ANALYTICS_MODE = _analytics_mode} if _analytics_mode != "identified" and not _obs_browser_off(bundle) else {})
}

# The runtime config keys of the release handshake's browser half
# (@reliantlabs/forge-web-runtime release.ts reads them itself, so an app gets
# the behaviour by upgrading the runtime, not by editing a file it owns).
# Web frontends only: a React Native app has no runtime config document.
#
#   FORGE_RELEASE       Bundle.release: the release this document was
#                       rendered for, which the tab sends as x-forge-release
#                       and compares with the service's. Absent when no
#                       release names the render (dev), and the handshake
#                       then only reads.
#   FORGE_RELEASE_SEQ   its sequence, from the `release_seqs` option
#                       (_release_seqs), when forge knows it.
#   SKEW_HANDSHAKE      "false" only: skew.handshake = False.
#   SKEW_RELOAD         skew.reload resolved, only when it is not the
#                       default "prompt".
#   SKEW_CHUNK_RELOAD   "false" only: skew.reload_on_chunk_error = False.
#
# A hosted frontend publishes them in its StaticSite spec like any other key:
# the release is the deploy's, which the control plane does not rewrite.
_skew_runtime_config = lambda f: Frontend, bundle: Bundle -> {str:str} {
    _s = f.skew
    _seqs = _release_seqs()
    _rel = bundle.release
    _reload = (_s.reload if _s.reload else ("prompt" if _s.handshake else "off")) if _s else "prompt"
    {} if f.type not in ["nextjs", "vite"] else \
        ({FORGE_RELEASE = _rel} if _rel else {}) \
        | ({FORGE_RELEASE_SEQ = str(_seqs[_rel])} if _rel and _rel in _seqs else {}) \
        | ({SKEW_HANDSHAKE = "false"} if _s and not _s.handshake else {}) \
        | ({SKEW_RELOAD = _reload} if _s and _s.handshake and _reload != "prompt" else {}) \
        | ({SKEW_CHUNK_RELOAD = "false"} if _s and not _s.reload_on_chunk_error else {})
}

# The framework's build/dev variable for the browser ingest path.
_otel_endpoint_var = lambda f: Frontend -> str {
    ("NEXT_PUBLIC_" if f.type == "nextjs" else ("VITE_" if f.type == "vite" else "EXPO_PUBLIC_")) + "OTEL_ENDPOINT"
}

# A frontend's runtime_config as the StaticSite spec's `runtimeConfig` wire
# shape, references KEPT (the hosted lowering). Every name is still checked,
# so a typo fails at load rather than at the operator.
_runtime_config_spec = lambda f: Frontend, bundle: Bundle -> {str:} {
    _names = _env_names(bundle.workloads, bundle.infra, bundle.frontends)
    _rcfg = _runtime_config_declared(f, bundle)
    _bad = [k + " -> " + v.name for k, v in _rcfg if typeof(v) != "str" and v.name not in _names]
    assert len(_bad) == 0, \
        "Frontend '${f.name}'.runtime_config: forge.WorkloadURL names a workload this environment does not declare: " \
        + ", ".join(_bad) + ". Declared workloads: " + ", ".join(_names) + "."
    {k: ({"value": v} if typeof(v) == "str" else {"workloadURL": {"name": _require_hosted_url_target(v.name, "Frontend '" + f.name + "'.runtime_config." + k, bundle) if _frontend_hosted(f) else v.name}}) for k, v in _rcfg}
}

# A frontend's runtime_config RESOLVED to literals — the document forge
# writes itself. Empty for an OnHosted frontend (the control plane writes it).
_runtime_config_resolved = lambda f: Frontend, bundle: Bundle -> {str:str} {
    {} if _frontend_hosted(f) else \
        {k: (v if typeof(v) == "str" else _require_workload_url(v.name, "Frontend '" + f.name + "'.runtime_config." + k, bundle)) for k, v in _runtime_config_declared(f, bundle)}
}

# The workload a Frontend.apis entry names: a string is the name itself.
_api_target = lambda v: any -> str {
    v if typeof(v) == "str" else (v.workload if typeof(v) == "ClusterWorkload" else v.name)
}

# A hosted frontend's apis entry the platform serves from its own cluster: an
# explicit forge.ClusterWorkload whose target this env runs on a cluster. One
# whose target is hosted here is an ordinary named API.
_api_on_cluster = lambda v: any, bundle: Bundle -> bool {
    typeof(v) == "ClusterWorkload" and any w in bundle.workloads {
        w.name == v.workload and w.runtime and w.runtime.type == "cluster"
    }
}

# A frontend's named same-origin APIs as {name: workload}, every target
# checked against THE TRUST RULE (kcl/schema.k Frontend.apis): a workload
# this env's Bundle declares — not a frontend, not infra, never a URL — and,
# for an OnHosted frontend, one the platform runs, since it is the platform
# that routes /_api/@<name> to it. A hosted frontend's forge.ClusterWorkload
# entries on a cluster are not here but in _frontend_cluster_apis.
_frontend_apis = lambda f: Frontend, bundle: Bundle -> {str:str} {
    assert not f.apis or f.type in ["nextjs", "vite"], \
        "Frontend '${f.name}'.apis: named same-origin APIs are paths on the page's own origin, and a ${f.type} frontend has no page origin. Give it the backends' URLs in its config instead"
    _workloads = [w.name for w in bundle.workloads]
    _bad = [k + " -> " + _api_target(v) for k, v in f.apis if _api_target(v) not in _workloads]
    assert len(_bad) == 0, \
        "Frontend '${f.name}'.apis names a workload this environment does not declare: " + ", ".join(_bad) \
        + ". The session cookie reaches every named API, so each must be a workload of this env's Bundle (declared: " \
        + ", ".join(_workloads) + "). Call a backend elsewhere by a literal URL in runtime_config instead."
    {k: (_require_hosted_url_target(_api_target(v), "Frontend '" + f.name + "'.apis." + k, bundle) if _frontend_hosted(f) else _api_target(v)) for k, v in f.apis if not (_frontend_hosted(f) and _api_on_cluster(v, bundle))}
}

# A hosted frontend's named APIs on the control plane's own cluster
# (forge.ClusterWorkload) as {name: workload}, past the same trust rule
# (_frontend_apis checks every entry). Kept apart from `apis` on the wire so a
# control plane that does not serve them refuses the deploy instead of waiting
# on a workload it will never run.
_frontend_cluster_apis = lambda f: Frontend, bundle: Bundle -> {str:str} {
    {k: _api_target(v) for k, v in f.apis if _frontend_hosted(f) and _api_on_cluster(v, bundle)}
}

# A frontend's named APIs RESOLVED to each workload's own URL, for the
# config.js forge writes itself. Empty for an OnHosted frontend (the control
# plane writes `/_api/@<name>`). A dev server (OnHost) proxies the
# same-origin paths, so its URLs are best effort: `forge env up` resolves
# each upstream again after it assigns undeclared host ports.
_frontend_api_urls = lambda f: Frontend, bundle: Bundle -> {str:str} {
    _apis = _frontend_apis(f, bundle)
    _where = lambda k: str -> str { "Frontend '" + f.name + "'.apis." + k }
    _dev = {k: wurl_lib.resolve(w, bundle, "localhost") for k, w in _apis} if f.runtime.type == "host" else {}
    {} if _frontend_hosted(f) else \
        ({k: u for k, u in _dev if u} if f.runtime.type == "host" else {k: _require_workload_url(w, _where(k), bundle) for k, w in _apis})
}

# output.frontends[].runtime: {type, ...} — the dispatch key. Only the
# fields the runtime's consumer reads; optional ones project as null.
_render_frontend_runtime = lambda rt: any -> any {
    {
        "type": "bucket"
        "bucket": rt.bucket
        "cdn": _render_static_site_cdn(rt.cdn) if rt.cdn else None
        # keep_releases projects UNCONDITIONALLY, including its 0 ("retain
        # everything") value. A `if rt.keep_releases else None` would erase
        # exactly the setting that says "never delete", and the consumer
        # would read the absent key as the default 10 and start pruning a
        # bucket the author asked it to leave alone.
        "keep_releases": rt.keep_releases
        "keep_asset_releases": rt.keep_asset_releases
    } if rt.type == "bucket" else ({
        "type": "firebase"
        "project": rt.project
        "site": rt.site
        "target": rt.target if rt.target else None
        "spa_fallback": rt.spa_fallback if rt.spa_fallback else None
        "rewrites": rt.rewrites if rt.rewrites else []
        "keep_asset_releases": rt.keep_asset_releases
    } if rt.type == "firebase" else ({
        # Hosted asset retention, rendered only when declared: every
        # hosted frontend that does not say renders exactly as before, and
        # the platform applies its default (10).
        "type": "hosted"
        "keep_asset_releases": rt.keep_asset_releases
    } if rt.type == "hosted" and rt.keep_asset_releases != None and rt.keep_asset_releases != Undefined else {"type": rt.type}))
}

# A frontend's FrontendSkew, rendered with `reload` resolved (unset: "prompt"
# with the handshake on, "off" without it). Rendered only when declared.
_render_frontend_skew = lambda s: FrontendSkew -> any {
    {
        "handshake": s.handshake
        "reload": s.reload if s.reload else ("prompt" if s.handshake else "off")
        "reload_on_chunk_error": s.reload_on_chunk_error
    }
}

_render_frontend = lambda f: Frontend, bundle: Bundle -> any {
    _bad = _frontend_violations(f)
    assert len(_bad) == 0, "frontend '${f.name}' cannot run on the ${f.runtime.type} runtime:\n  - " + "\n  - ".join(_bad)
    # Computed BEFORE the literal: a KCL dict key is in scope for the
    # entries after it, so the "bundle" key would shadow the Bundle.
    _rc = _runtime_config_resolved(f, bundle)
    _rc_spec = _runtime_config_spec(f, bundle)
    # Named same-origin APIs (Frontend.apis): rendered only when declared,
    # so every other frontend renders byte-identically.
    _apis = _frontend_apis(f, bundle)
    _api_urls = _frontend_api_urls(f, bundle)
    _cluster_apis = _frontend_cluster_apis(f, bundle)
    {
        "name": f.name
        if f.release_dependencies is not Undefined:
            "release_dependencies": f.release_dependencies
        "type": f.type
        "path": f.path if f.path else None
        "source": _render_git_source(f.source) if f.source else None
        "dev_runner": f.dev_runner
        "port": f.port if f.port != Undefined else None
        "env_file": f.env_file if f.env_file else None
        "env_vars": [_render_frontend_env_var(e, f, bundle) for e in f.env_vars if not (_obs_browser_off(bundle) and f.type != "static" and e.name == _otel_endpoint_var(f))] \
            + ([_render_env_var(EnvVar {name = _otel_endpoint_var(f), value = "off"})] if _obs_browser_off(bundle) and f.type != "static" else [])
        "config": _render_frontend_config(f.config) if f.config else None
        "runtime": _render_frontend_runtime(f.runtime)
        # Where an OnHosted frontend's release is pushed: the reference the
        # frontend DECLARES. Go appends the platform's static.v1 layout.
        "image": f.image if f.image else None
        # The static build, on the frontend: every publishing runtime
        # builds and assembles the same way.
        "public_dir": _public_dir(f)
        "asset_dir": _asset_dir(f) if _asset_dir(f) else None
        "base_path": f.base_path if f.base_path else None
        "bundle": [_render_bundle_dir(b) for b in f.bundle]
        "cache_control": [_render_cache_rule(r) for r in f.cache_control]
        # The browser's runtime config, as DECLARED (references kept) and as
        # RESOLVED for a frontend forge serves or publishes itself. The Go
        # side layers `runtime_config` over the typed per-env config for
        # config.js, and an OnHosted frontend publishes `runtime_config_spec`
        # as the StaticSite spec's runtimeConfig.
        "runtime_config": _rc
        "runtime_config_spec": _rc_spec
    } | ({"apis": _apis, "api_urls": _api_urls} if f.apis else {}) \
      | ({"cluster_apis": _cluster_apis} if _cluster_apis else {}) \
      | ({"fixtures_allow_live": [{"key": a.key, "reason": a.reason} for a in f.fixtures.allow_live]} if f.fixtures and f.fixtures.allow_live else {}) \
      | ({"routes": f.routes} if f.routes else {}) \
      | ({"changes_from_source": False} if f.changes_from_source == False else {}) \
      | ({"release_urls": False} if f.release_urls == False else {}) \
      | ({"telemetry": _render_browser_telemetry(f.telemetry)} if f.telemetry else {}) \
      | ({"sourcemaps": f.telemetry.sourcemaps} if f.telemetry and f.telemetry.sourcemaps != "publish" else {}) \
      | ({"markdown_negotiation": True} if f.markdown_negotiation else {}) \
      | ({"build_cmd": f.build_cmd} if f.build_cmd else {}) \
      | ({"dev_cmd": f.dev_cmd} if f.dev_cmd else {}) \
      | ({"skew": _render_frontend_skew(f.skew)} if f.skew else {}) \
      | ({"edge_logs": False} if f.runtime.type == "hosted" and _obs_edge_off(bundle) else {})
}

# Render an EnvVar to its stable dict form. Unset / empty-string
# defaults project as `null` so the consumer sees stable keys — EXCEPT
# `value`, which preserves an explicitly-set empty string (rendered as
# `""`, not `null`). Empty-string `value` is a legal disable sentinel
# downstream (e.g. RUNTIME_CLASS_NAME="" to skip runtimeClassName).
#
# A frontend's env var lowers a forge.FrontendURL by where its TARGET runs
# (kcl/schema.k FrontendURL): a dev server's URL is known now, so it becomes
# the value; a hosted frontend's hostname is the control plane's, so the
# reference is kept for the build to resolve (`frontend_url`, value null);
# every other runtime has no hostname forge knows, and is refused. Every
# var that carries no FrontendURL renders exactly as _render_env_var does.
_render_frontend_env_var = lambda ev: EnvVar, f: Frontend, bundle: Bundle -> any {
    _r = _render_env_var(ev)
    (_r | _frontend_url_lowered(ev.name, ev.frontend_url, f, bundle)) if ev.frontend_url else _r
}

_frontend_url_lowered = lambda name: str, ref: FrontendURL, f: Frontend, bundle: Bundle -> any {
    _where = "frontend '${f.name}' env_vars ${name}"
    _targets = [t for t in bundle.frontends if t.name == ref.frontend]
    assert _targets, \
        "${_where}: forge.FrontendURL names frontend '${ref.frontend}', which this environment does not declare. " \
        + "Declared frontends: " + ", ".join([t.name for t in bundle.frontends]) + "."
    _t = _targets[0]
    _type = _t.runtime.type if _t.runtime else ""
    assert _type in ["host", "hosted"], \
        "${_where}: forge.FrontendURL '${ref.frontend}' runs on the ${_type} runtime, whose public hostname forge does not know " \
        + "(it is your CDN's or your Firebase site's). Set ${name} to the site's URL as a literal: forge.EnvVar {name = \"${name}\", value = \"https://example.com\"}."
    # A dev server's URL baked into a published build would ship localhost
    # as the site's canonical origin.
    assert not (_type == "host" and f.runtime and f.runtime.type != "host"), \
        "${_where}: forge.FrontendURL '${ref.frontend}' is a dev server (forge.OnHost), and frontend '${f.name}' publishes a build on the ${f.runtime.type} runtime: " \
        + "the build would carry http://localhost as its origin. Name a hosted frontend, or set ${name} to a literal value."
    # A hosted target's hostname is resolved only by a build forge runs (a
    # hosted release, a bucket/Firebase/BuildOnly deploy). A dev server is
    # not one, so it would see the variable empty.
    assert not (_type == "hosted" and f.runtime and f.runtime.type == "host"), \
        "${_where}: forge.FrontendURL '${ref.frontend}' is a hosted site, and frontend '${f.name}' is a dev server (forge.OnHost), which forge does not build: " \
        + "nothing would resolve the hosted hostname. Name a dev-served frontend of this env, or set ${name} to a literal value."
    {"value": "http://localhost:" + str(_t.port) + (_t.base_path if _t.base_path else "")} if _type == "host" \
        else {"frontend_url": {"frontend": ref.frontend}}
}

_render_env_var = lambda ev: EnvVar -> any {
    {
        "name": ev.name
        "value": ev.value if ev.value != Undefined else None
        "secret_ref": ev.secret_ref if ev.secret_ref else None
        "secret_key": ev.secret_key if ev.secret_key else None
        "config_map_ref": ev.config_map_ref if ev.config_map_ref else None
        "config_map_key": ev.config_map_key if ev.config_map_key else None
        # Carried for the SECRET PRE-FLIGHT, which reads these entities and
        # has no proto in hand. Emitted only when true so the JSON contract is
        # unchanged for every var that does not set it. Without this the
        # annotation dies here — the flag survives proto -> codegen -> KCL and
        # then silently fails to reach the one consumer that acts on it.
        "secret_optional": True if ev.secret_optional else None
    }
}


_render_build_variant = lambda bv: BuildVariant -> any {
    {
        "name": bv.name
        "ldflags": bv.ldflags
        "tags": bv.tags
        "goos": bv.goos if bv.goos else None
        "goarch": bv.goarch if bv.goarch else None
        "env_at_build": bv.env if bv.env else None
        "output_name": bv.output_name if bv.output_name else None
    }
}


# A build's PGO (kcl/schema.k PGO), every field explicit. An unset `enabled`
# renders true, as it did when true was its default; `opt_in` marks the one the
# build sets itself, since an unset one follows the env. A GoBuild whose
# PGO is the default renders no `pgo` key, so an env that declares none
# renders exactly as it did before PGO existed; the Go decoder reads an
# absent key as the defaults.
_render_pgo = lambda p: PGO -> any {
    {
        "enabled": p.enabled != False
        if typeof(p.enabled) == "bool" and p.enabled:
            "opt_in": True
        "from_env": p.from_env
        "since": p.since
        "min_weight": p.min_weight
        "services": p.services
    }
}

_pgo_is_default = lambda p: PGO -> bool {
    typeof(p.enabled) != "bool" and not p.from_env and p.since == "168h" and p.min_weight == "10s" and not p.services
}

# A build's declared outputs (kcl/schema.k BuildOutput). A build that
# declares none renders no `outputs` key, so every existing render is
# byte-identical; an output's optional fields are emitted only when set, and
# keep_copy only when it moves off its default (True).
_render_build_outputs = lambda outputs: [BuildOutput] -> any {
    [{"path": o.path} | ({"platform": o.platform} if o.platform else {}) \
        | ({"version_cmd": o.version_cmd} if o.version_cmd else {}) \
        | ({"uri_cmd": o.uri_cmd} if o.uri_cmd else {}) \
        | ({"sbom_from": o.sbom_from} if o.sbom_from else {}) \
        | ({"kind": o.kind} if o.kind else {}) \
        | ({"client_app": o.client_app} if o.client_app else {}) \
        | ({"keep_copy": False} if not o.keep_copy else {}) for o in outputs]
}

_render_go_build = lambda b: GoBuild -> any {
    {
        "type": "go"
        "output_name": b.output_name if b.output_name else None
        "unit": b.unit if b.unit else None
        "inputs_file": b.inputs_file if b.inputs_file else None
        if b.outputs:
            "outputs": _render_build_outputs(b.outputs)
        "cmd": b.cmd
        "goos": b.goos if b.goos else None
        "goarch": b.goarch if b.goarch else None
        "ldflags": b.ldflags
        "tags": b.tags
        "flags": b.flags
        "env": b.env if b.env else {}
        if not _pgo_is_default(b.pgo):
            "pgo": _render_pgo(b.pgo)
        # The binary's own coverage answer (kcl/schema.k Tests); absent
        # follows the env's.
        if typeof(b.coverage) == "bool":
            "coverage": b.coverage
    }
}

_render_docker_build = lambda b: DockerBuild -> any {
    {
        "type": "docker"
        "output_name": b.output_name if b.output_name else None
        "unit": b.unit if b.unit else None
        "inputs_file": b.inputs_file if b.inputs_file else None
        if b.outputs:
            "outputs": _render_build_outputs(b.outputs)
        # A path string, or a GitSource pin projected in its stable dict form.
        "dockerfile": _render_git_source_member(b.dockerfile) if typeof(b.dockerfile) == "GitSource" else b.dockerfile
        # The MAIN build context (a project-root-relative dir, or a GitSource
        # pin). None is the project root, which is how every build behaved
        # before this existed.
        "context": _render_git_source_member(b.context) if typeof(b.context) == "GitSource" else (b.context if b.context else None)
        "platform": b.platform if b.platform else None
        "target": b.target if b.target else None
        "build_args": b.build_args if b.build_args else {}
        # Named build contexts; empty falls back to forge.yaml's
        # docker.build_contexts. Where the image goes is the workload's
        # `image`, not a field here.
        "build_contexts": b.build_contexts if b.build_contexts else {}
        # Per-binary PGO, keyed by package path; absent when none is named.
        if b.pgo:
            "pgo": {k: _render_pgo(v) for k, v in b.pgo}
        # Per-binary coverage, keyed by package path; absent when none is named.
        if b.coverage:
            "coverage": b.coverage
        # The files a --release build compares to reuse an earlier image;
        # absent when none are declared.
        if b.inputs:
            "inputs": b.inputs
        # The stack whose maintained Dockerfile forge renders at build time;
        # absent for a Dockerfile of the repository's own.
        if b.stack:
            "stack": b.stack
    }
}

_render_shell_build = lambda b: ShellBuild -> any {
    {
        "type": "shell"
        "output_name": b.output_name if b.output_name else None
        "unit": b.unit if b.unit else None
        "inputs_file": b.inputs_file if b.inputs_file else None
        if b.outputs:
            "outputs": _render_build_outputs(b.outputs)
        "cmd": b.cmd
        "cwd": b.cwd if b.cwd else None
        if b.source:
            "source": {"repo": b.source.repo, "ref": b.source.ref, "subdir": b.source.subdir}
        "env": b.env if b.env else {}
        if b.built_images:
            "built_images": b.built_images
        if b.inputs:
            "inputs": b.inputs
        # Per-binary PGO (ShellPGO), keyed by cwd-relative package path;
        # absent when none is named.
        if b.pgo:
            "pgo": {k: _render_pgo(v) | {"out": v.out, "namespace": v.namespace} for k, v in b.pgo}
    }
}

_render_remote_build = lambda b: RemoteBuild -> any {
    {
        "type": "remote"
        "output_name": b.output_name if b.output_name else None
        "unit": b.unit if b.unit else None
        "inputs_file": b.inputs_file if b.inputs_file else None
        # The source pin is projected as a nested dict rather than
        # flattened, so the Go side decodes the SAME GitSource shape the
        # frontend and image halves already use instead of a second
        # spelling of repo/ref/subdir that could drift from it.
        "source": {
            "repo": b.source.repo
            "ref": b.source.ref
            "subdir": b.source.subdir if b.source.subdir else None
        }
        "dockerfile": b.dockerfile
        "target": b.target if b.target else None
        "platform": b.platform
        "build_args": b.build_args if b.build_args else {}
        "cpu_millicores": b.cpu_millicores
        "memory_bytes": b.memory_bytes
        "cache_gib": b.cache_gib
        "timeout_seconds": b.timeout_seconds
    }
}


_render_bundle_dir = lambda b: BundleDir -> any {
    {
        "src": b.src
        "dest": b.dest
    }
}

_render_cache_rule = lambda r: CacheRule -> any {
    {
        "pattern": r.pattern
        "cache_control": r.cache_control
    }
}

# An absent `cdn` block projects as null, which the Go consumer reads as
# "bucket served directly, invalidate nothing" — distinct from a declared
# block whose `invalidate` happens to be "none" (a CDN exists, the deploy
# deliberately leaves its cache alone).
_render_static_site_cdn = lambda c: StaticSiteCDN -> any {
    {
        "url_map": c.url_map
        "invalidate": c.invalidate
        "extra_invalidate_paths": c.extra_invalidate_paths
    }
}


# Render a FrontendConfig to its stable dict form. Optional string knobs
# project as `null` when unset so the consumer sees stable keys; `mock`
# and `telemetry_disabled` always carry their (defaulted) value. An unset
# `config` block projects as `null` (see _render_frontend).
_render_frontend_config = lambda c: FrontendConfig -> any {
    {
        "api_url": c.api_url if c.api_url else None
        "mock": c.mock
        "otel_endpoint": c.otel_endpoint if c.otel_endpoint else None
        "environment": c.environment if c.environment else None
        "telemetry_disabled": c.telemetry_disabled
    }
}

# Render a BrowserTelemetry to its stable dict form. An unset `telemetry` is
# omitted from the frontend (see _render_frontend), so a frontend that declares
# none renders exactly as it did before the field.
_render_browser_telemetry = lambda t: BrowserTelemetry -> any {
    {
        "console_capture": t.console_capture
        "replay": t.replay
        "replay_sample_rate": t.replay_sample_rate
        "sourcemaps": t.sourcemaps
        "service_name": t.service_name if t.service_name else None
        "errors": {"ignore": t.errors.ignore}
        "funnels": [_render_funnel(f) for f in t.funnels]
    } | ({"analytics": _render_analytics(t.analytics)} if t.analytics else {})
}

# Render a Funnel. `steps` stays the list of event names every consumer
# reads; a funnel with any forge.Step adds `step_filters`, one per step
# ({} for a bare name), so a funnel of bare names renders as it always did.
_render_funnel = lambda f: Funnel -> any {
    {
        "id": f.id
        "title": f.title if f.title else None
        "steps": [_step_event(s) for s in f.steps]
        "window": f.window
        "by": f.by
    } | ({"step_filters": [{} if typeof(s) == "str" else ({"where": s.where} if s.where else {}) | ({"within": s.within} if s.within else {}) for s in f.steps]} if not all s in f.steps { typeof(s) == "str" } else {})
}

# Render a ProjectAnalytics (Observability.analytics).
_render_project_analytics = lambda a: ProjectAnalytics -> any {
    {
        "funnels": [_render_funnel(f) for f in a.funnels]
        "counts": [{
            "id": c.id
            "title": c.title if c.title else None
            "event": c.event
            "group_by": c.group_by
        } for c in a.counts]
    } | ({"not_activity": a.not_activity} if a.not_activity else {}) | ({"exclude_users_with": a.exclude_users_with} if a.exclude_users_with else {}) \
      | ({"exclude_user_ids": a.exclude_user_ids} if a.exclude_user_ids else {}) \
      | ({"mode": a.mode} if a.mode != "identified" else {}) | ({"properties": a.properties} if a.properties else {})
}

# The env's product-analytics ceiling (ProjectAnalytics.mode): "identified"
# when it declares none.
_env_analytics_mode = lambda b: Bundle -> str {
    b.observability.analytics.mode if b.observability and b.observability.analytics else "identified"
}

# A frontend's analytics mode capped at the env's: an "off" or "aggregate"
# env lowers every frontend to it; "identified" and "full" cap nothing (full
# is a browser-only upgrade the server stores as identified).
_capped_analytics_mode = lambda fmode: str, emode: str -> str {
    emode if emode in ["off", "aggregate"] and _ANALYTICS_RANK[emode] < _ANALYTICS_RANK[fmode] else fmode
}
_ANALYTICS_RANK = {"off": 0, "aggregate": 1, "identified": 2, "full": 3}

# Render an Analytics to its stable dict form. `activation` and
# `activation_window` render null when unset, so forge generate, which merges
# every frontend's declaration into the project's dashboards, can tell a
# declaration from a default (the defaults are the dashboards'). An unset
# `analytics` is omitted from the telemetry (above), so a frontend that
# declares none renders exactly as it did before the field; so does a goal
# without `ad_conversions`. Channel
# conditions are lowercased: they are matched case-insensitively.
_render_analytics = lambda a: Analytics -> any {
    {
        "mode": a.mode
        "goals": [{
            "id": g.id
            "title": g.title if g.title else None
            "event": g.event if g.event else None
            "route": g.route if g.route else None
            # Only when declared, so a goal without one renders as before.
            **({"ad_conversions": [{"platform": c.platform, "action": c.action} for c in g.ad_conversions]} if g.ad_conversions else {})
        } for g in a.goals]
        "activation": a.activation if a.activation else None
        "activation_window": a.activation_window if a.activation_window else None
        "channels": [{
            "host": c.host.lower() if c.host else None
            "source": c.source.lower() if c.source else None
            "medium": c.medium.lower() if c.medium else None
            "channel": c.channel
        } for c in a.channels]
        "dashboards": a.dashboards
    }
}

# Render a GitSource to its stable dict form. An unset `source` projects
# as `null` (see _render_frontend), so a path-declared frontend renders
# byte-identically to what it did before cross-repo sources existed.
_render_git_source = lambda s: GitSource -> any {
    {
        "repo": s.repo
        "ref": s.ref
        "subdir": s.subdir if s.subdir else None
    }
}


# _render_git_source for the GitSource member of a `str | GitSource` union
# (DockerBuild.context / dockerfile): untyped, because KCL types the union
# value as the union even after the typeof() guard selects the member.
_render_git_source_member = lambda s -> any {
    {
        "repo": s.repo
        "ref": s.ref
        "subdir": s.subdir if s.subdir else None
    }
}

_render_gateway_listener = lambda l: GatewayListener -> any {
    {
        "name": l.name
        "port": l.port
        "protocol": l.protocol
        "path_prefix": l.path_prefix if l.path_prefix else None
        # Per-listener hostname / TLS. Null means "inherit the gateway's"
        # — consumers (dev urls, doctor, graph) apply the same fallback
        # the renderer does rather than seeing a pre-resolved value, so
        # the JSON stays a faithful projection of what was declared.
        "hostname": l.hostname if l.hostname else None
        "tls": _render_gateway_tls(l.tls) if l.tls else None
    }
}

_render_gateway_tls = lambda t: GatewayTLS -> any {
    {
        "cert_issuer": t.cert_issuer if t.cert_issuer else None
        "secret_name": t.secret_name if t.secret_name else None
        "certmap": t.certmap if t.certmap else None
        "mode": t.mode
    }
}

_render_gateway_address = lambda a: GatewayAddress -> any {
    {
        "type": a.type
        "value": a.value
    }
}

_render_gateway = lambda g: Gateway -> any {
    {
        "name": g.name
        "gateway_class_name": g.gateway_class_name
        "host": g.host if g.host else None
        "tls": _render_gateway_tls(g.tls) if g.tls else None
        "listeners": [_render_gateway_listener(l) for l in g.listeners]
        "addresses": [_render_gateway_address(a) for a in g.addresses] if g.addresses else None
        # cluster is a forge.Cluster REFERENCE; the machine-facing JSON
        # carries the DENORMALIZED kubectl context (k3d-<name>) the scoper
        # matches against — never the bare name.
        "cluster": g.cluster.context if g.cluster else None
    }
}

# The route JSON projections carry what was DECLARED, not what the
# manifest resolved to: `workload` stays a workload NAME and `port` stays
# null when it was inferred. Consumers that need the resolved backend read
# output.manifests, which is the authority; a pre-resolved copy here would
# be a second one that can disagree.
_render_route_retries = lambda r: RouteRetries -> any {
    {
        "on": r.on
        "attempts": r.attempts
        "per_try_timeout": r.per_try_timeout if r.per_try_timeout != Undefined else None
    }
}

_render_route_health_check = lambda hc: RouteHealthCheck -> any {
    {
        "path": hc.path
        "expected_statuses": hc.expected_statuses if hc.expected_statuses != Undefined else None
        "interval": hc.interval
        "timeout": hc.timeout
        "unhealthy_threshold": hc.unhealthy_threshold
        "healthy_threshold": hc.healthy_threshold
    }
}

_render_route_outlier_detection = lambda od: RouteOutlierDetection -> any {
    {
        "consecutive_5xx": od.consecutive_5xx
        "consecutive_gateway_errors": od.consecutive_gateway_errors
        "interval": od.interval
        "base_ejection_time": od.base_ejection_time
        "max_ejection_percent": od.max_ejection_percent
    }
}

_render_route_traffic = lambda t: RouteTraffic -> any {
    {
        "retries": _render_route_retries(t.retries) if t.retries != Undefined else None
        "timeout": t.timeout if t.timeout != Undefined else None
        "health_check": _render_route_health_check(t.health_check) if t.health_check != Undefined else None
        "outlier_detection": _render_route_outlier_detection(t.outlier_detection) if t.outlier_detection != Undefined else None
    }
}

_render_http_route = lambda r: HTTPRoute -> any {
    {
        "name": r.name
        "gateway": r.gateway
        "listener": r.listener
        "service": r.service if r.service else None
        "workload": r.workload if r.workload else None
        "port": r.port if r.port != Undefined else None
        "host": r.host if r.host else None
        "path": r.path if r.path else None
        "traffic": _render_route_traffic(r.traffic) if r.traffic != Undefined else None
        # forge.Cluster reference -> denormalized kubectl context.
        "cluster": r.cluster.context if r.cluster else None
    }
}

_render_grpc_route = lambda r: GRPCRoute -> any {
    {
        "name": r.name
        "gateway": r.gateway
        "listener": r.listener
        "service": r.service if r.service else None
        "workload": r.workload if r.workload else None
        "port": r.port if r.port != Undefined else None
        "host": r.host if r.host else None
        "path": r.path if r.path else None
        "traffic": _render_route_traffic(r.traffic) if r.traffic != Undefined else None
        # forge.Cluster reference -> denormalized kubectl context.
        "cluster": r.cluster.context if r.cluster else None
    }
}

_render_config_map = lambda cm: ConfigMap -> any {
    {
        "name": cm.name
        "namespace": cm.namespace if cm.namespace else None
        "data": cm.data
        "labels": cm.labels
        "annotations": cm.annotations
    }
}


# RuntimeClass JSON projection — stable shape mirroring the schema.
# `overhead` / `scheduling` pass through as raw dicts (or null when
# unset) so the Go consumer can re-emit them into the k8s manifest
# without per-field translation.
_render_runtime_class = lambda rc: RuntimeClass -> any {
    {
        "name": rc.name
        "handler": rc.handler
        "overhead": rc.overhead if rc.overhead else None
        "scheduling": rc.scheduling if rc.scheduling else None
    }
}


# Render a Cluster to its stable dict form. Optional fields project as
# null (not omitted) so the Go consumer (ClusterEntity) sees stable
# keys; servers/agents always carry their (defaulted) int.
#
# Ownership is the `owner` reference; the render layer projects the
# DERIVED `network` (k3d-<owner.name>, null for an owner cluster) and
# `registry_inherit` (true for a secondary) — the two behaviors the
# stringly `network` + `registry_mirror = "inherit"` pair used to carry.
# `context` (k3d-<name>) is projected too so a Go-side consumer can read
# the kubectl context without re-deriving the prefix.
_render_cluster = lambda c: Cluster -> any {
    {
        "name": c.name
        "context": c.context
        "config": c.config if c.config else None
        "image": c.image
        "network": c.network if c.network else None
        "registry_inherit": c.registry_inherit
        "servers": c.servers
        "agents": c.agents
        "api_port": c.api_port if c.api_port else None
        "ingress": c.ingress if c.ingress else None
        "host_ports": c.host_ports if c.host_ports else None
        # The pod / Service CIDRs, emitted ONLY when declared. A CONDITIONAL
        # KEY, not a `None` value like the fields above: the Go side turns a
        # present key into a `--cluster-cidr` k3s arg, so a projected null
        # would be a new key in every existing cluster's JSON for a capability
        # it never asked for. Unset must be indistinguishable from before.
        if c.cluster_cidr:
            "cluster_cidr": c.cluster_cidr
        if c.service_cidr:
            "service_cidr": c.service_cidr
        # NOTE: `kubeconfig` is deliberately NOT projected. It is a HOST fact
        # resolved per-render for KCL consumers to reference
        # (ClusterClient.host_kubeconfig_path); the Go reconcile that reads
        # this entity already knows the machine's kubeconfig without being
        # told, and projecting it would put a machine-specific absolute path
        # into the rendered contract that `forge env render` prints.
    }
}

# Render a KubeconfigSecret to its stable dict form. The CLI mints the
# kubeconfig + applies the Secret Go-side (the IP is resolved fresh, never
# in KCL); this projection only carries the DECLARATION. Never appears in
# render_manifests — the Secret has a runtime-minted value, not a static one.
# The declared charts plus the one chart each ExternalSecretsOperator lowers
# to (lib/eso.k). Built through HelmChart so its check: block runs.
_all_helm_charts = lambda b: Bundle -> [HelmChart] {
    b.helm_charts + [HelmChart {**eso_lib.eso_chart(e, eso_lib.eso_owner(b.project, b.env), es_lib.admission_defaults(b, _primary_target(b), _eso_context(e), _database_credential_secrets(b)))} for e in b.external_secrets_operators] \
        + ([HelmChart {**_flux_delivery_chart(b)}] if b.applier == "flux" else [])
}

# ── applier = "flux": the self-hosted delivery ──────────────────────
#
# The Flux chart lib/flux_delivery.k composes, added to the env's bootstrap
# charts (target flux-delivery), and the resolved declaration Go reads to
# derive the apply identities and copy the pull Secret.

_FLUX_CHART_OCI = flux_lib.FLUX_CHART_OCI

# The env's delivery namespace: declared, else forge-delivery-<project>-<env>.
# Fields, not the Bundle, so a schema `check:` can call it.
_flux_delivery_ns = lambda fd: any, project: str, env: str -> str {
    fd.namespace if fd and fd.namespace else flux_delivery_lib.flux_delivery_namespace(project, env)
}

_flux_delivery_chart = lambda b: Bundle -> any {
    _fd = b.flux_delivery or FluxDelivery {}
    # No `cluster`: the env has exactly one (checked on Bundle), so the
    # chart's default, the env's primary cluster, is that one.
    flux_delivery_lib.flux_delivery_chart(b.env, _flux_delivery_ns(b.flux_delivery, b.project, b.env), _fd.apply_identities, _fd.values, _fd.placement, _fd.distribution)
}

# SIGNING ON A SELF-HOSTED DELIVERY IS AT MOST `audit` with the org's key.
# Only a control plane holds it, so an `enforce` would admit no release at
# all; it is recorded as asked and resolved to audit, and forge says so.
# `signing` with a `customer` or `keyless` key is not capped, and neither is
# `flux_verify` beside it: forge signs the env's images with that key at the
# cut and enforces them at promote, and signs each bundle it publishes for the
# env's Flux, whose OCIRepository then verifies it (spec.verify).
_flux_delivery_signing_cap = lambda mode: str -> str {
    "audit" if mode == "enforce" else mode
}
_flux_delivery_image_signing = lambda p: DeliveryPolicy -> bool {
    bool(p.signing) and p.signing.key != "org_kms"
}

_render_flux_delivery = lambda b: Bundle -> {str: any} {
    _fd = b.flux_delivery or FluxDelivery {}
    _p = b.delivery_policy or DeliveryPolicy {}
    _sign = _delivery_signing_mode(_p, bool(b.control_plane))
    _verify = _delivery_flux_verify_mode(_p, bool(b.control_plane))
    _ctx = _targeted_contexts(b.workloads, b.databases, b.cluster_target, b.gateways, b.http_routes, b.grpc_routes, b.helm_charts, b.manifests, b.generated, b.rendered_secrets, b.ml_stacks, b.observability)
    {
        "chart": flux_delivery_lib.FLUX_DELIVERY_CHART_NAME
        "env": b.env
        # The env's one cluster: where its Flux runs and every tree applies.
        "cluster": _ctx[0] if _ctx else ""
        "namespace": _flux_delivery_ns(b.flux_delivery, b.project, b.env)
        "resourceset": flux_delivery_lib.flux_delivery_resourceset_name(b.env)
        "apply_identities": _fd.apply_identities
        "delivery_scope": _fd.delivery_scope
        "pull_secret_from": _fd.pull_secret_from
        "pull_secret": flux_delivery_lib.FLUX_DELIVERY_PULL_SECRET if _fd.pull_secret_from else ""
        "registry": _fd.registry
        # Resolved as the shape records them: unset follows where the env
        # delivers (`off` without a control plane, forge #1653).
        "signing": {"requested": _sign, "effective": _sign if _flux_delivery_image_signing(_p) else _flux_delivery_signing_cap(_sign)}
        "flux_verify": {"requested": _verify, "effective": _verify if _flux_delivery_image_signing(_p) else _flux_delivery_signing_cap(_verify)}
    }
}

# Render a HelmChart (platform dependency) to its stable dict form. The
# CLI reads this list and runs `helm template <chart|oci> --version
# <version> --values <values> -n <namespace> --skip-crds` Go-side, stamps
# `app.kubernetes.io/name = name` on every rendered manifest, and folds
# them into the apply stream — so `--target <name>` selects them via the
# existing FilterManifestsByApp axis. `values` passes through verbatim.
# NEVER appears in render_manifests — the expansion is a Go-side shell-out
# (helm), not a KCL render.
# The labels forge stamps on every object an MLStack Install's chart renders,
# on either delivery: the component-owner stamp (the spelling lib/eso.k gives
# it) and the component.
_ml_chart_labels = lambda x: any, b: Bundle -> {str:str} {
    {
        "${eso_lib.ESO_COMPONENT_OWNER_LABEL}" = eso_lib.eso_owner(b.project, b.env)
        "${eso_lib.ESO_COMPONENT_LABEL}" = ML_COMPONENT_PREFIX + x.kind
    }
}

# An MLStack bundle Install's chart, as a `bundled_charts` entry: exactly the
# keys internal/cluster reads for a bundle chart (BundledChartOutput), plus
# its labels.
_render_ml_chart = lambda x: any, b: Bundle -> any {
    _h = x.chart
    {
        "name": _h.name
        "chart": _h.chart if _h.chart else None
        "repo": _h.repo if _h.repo else None
        "oci": _h.oci if _h.oci else None
        "version": _h.version
        "namespace": _h.namespace
        "values": _h.values
        "cluster": _eso_context(_h)
        "labels": _ml_chart_labels(x, b)
    }
}

_render_helm_chart = lambda h: HelmChart -> any {
    {
        "name": h.name
        "chart": h.chart if h.chart else None
        "repo": h.repo if h.repo else None
        "oci": h.oci if h.oci else None
        "version": h.version
        "namespace": h.namespace
        "values": h.values
        "crds": h.crds if h.crds else None
        # Raw manifests that ride the chart's --target (GatewayClass,
        # ClusterIssuers): applied with the chart, excluded from a bare
        # app deploy. The CLI stamps the chart's app-label and applies
        # them after the chart's controllers.
        "manifests": h.manifests if h.manifests else None
        # cluster is a forge.Cluster REFERENCE or a forge.ClusterTarget; the
        # machine-facing JSON carries the DENORMALIZED kubectl context
        # (k3d-<name>, or the target's own) the apply runs `kubectl --context`
        # with — never the bare name. Null => the env's primary cluster.
        "cluster": _eso_context(h) if h.cluster else None
        # True when `cluster` is a forge.ClusterTarget: the target IS the
        # declaration, so the deploy does not look for it in Bundle.clusters.
        "cluster_target": True if (h.cluster and typeof(h.cluster) == "ClusterTarget") else None
        # Metadata forge writes onto the Namespace it creates for the chart,
        # and whether a re-apply prunes the chart's departed objects.
        "namespace_labels": h.namespace_labels if h.namespace_labels else None
        "namespace_annotations": h.namespace_annotations if h.namespace_annotations else None
        "prune": h.prune
        "patches": h.patches if h.patches else None
    }
}

# Render an ExternalSecret prerequisite to its stable dict form. forge does
# NOT create this Secret — the projection is consumed by the render-time
# checklist + the deploy preflight (which BLOCKS when the declared-required
# Secret/key is absent on the live target). `value_group` projects null when
# unset (a standalone prereq, no byte-match group).
_render_external_secret = lambda s: ExternalSecret -> any {
    {
        "type": "secret"
        "name": s.name
        "namespace": s.namespace
        "keys": s.keys
        "reason": s.reason if s.reason else None
        "value_group": s.value_group if s.value_group else None
        # The declared clusters, as kubectl contexts. Absent when undeclared,
        # so the preflight's namespace inference and every existing render
        # are unchanged.
        if s.clusters:
            "clusters": [c.context if typeof(c) == "Cluster" else c.cluster for c in s.clusters]
        # Why a Secret is still provisioned out of band in an env that has
        # store-backed ones: `forge lint --secrets` holds it to a standard.
        if s.out_of_band_reason:
            "out_of_band_reason": s.out_of_band_reason
        # The store a Secret reads from, for the release shape (store_secrets,
        # generated_secrets, pins). Names and kinds only; a value never appears.
        if s.source:
            "source": _render_store_source(s.source)
    }
}

_render_store_source = lambda src: any -> any {
    {
        "store": {"type": src.store.type, if src.store.type == "gcpsm": "project": src.store.project}
        "data": src.data
        if src.generate:
            "generate": {n: _render_generated(g) for n, g in src.generate}
        if src.pin:
            "pin": src.pin
        if src.immutable:
            "immutable": sorted(src.immutable)
        if src.templates:
            "templates": src.templates
        "creation_policy": src.creation_policy
        if src.secret_type != "Opaque":
            "secret_type": src.secret_type
        if src.labels:
            "labels": src.labels
        if src.shadow:
            "shadow": True
        if src.cluster:
            "cluster": src.cluster
    }
}

_render_generated = lambda g: GeneratedSecret -> any {
    {
        "kind": g.kind
        "bytes": g.bytes
        "encoding": g.encoding
        "prefix": g.prefix
        "length": g.length
        "symbols": g.symbols
        "companion": g.companion
        "common_name": g.common_name
        "valid_days": g.valid_days
        if g.kind == "access_token":
            "scopes": g.scopes
            "ttl_days": g.ttl_days
    }
}

# The ESO installs, as the shape records them. `connected_cluster` is the name
# `forge cloud cluster connect` registered, when the cluster has one.
_render_bootstrap_source = lambda src: any -> any {
    {"type": src.type, if src.type == "gcpsm": "project": src.project}
}

_render_eso = lambda e: ExternalSecretsOperator -> any {
    {
        "cluster": _eso_context(e)
        "connected_cluster": e.cluster.connected_cluster if typeof(e.cluster) == "ClusterTarget" and e.cluster.connected_cluster else None
        "namespace": e.namespace
        "version": e.version
    }
}

# Render a ControlPlaneSecret: where it lands, what the control plane mints into
# it, and which connected cluster to deliver it through. Never a value.
_render_control_plane_secret = lambda s: ControlPlaneSecret, bundle: Bundle -> any {
    {
        "type": "control_plane_secret"
        "name": s.name
        "namespace": _cps_ns(s)
        "cluster": s.cluster.cluster
        "connected_cluster": _cps_connected(s.cluster.cluster, s.cluster, bundle.workloads, bundle.cluster_target, bundle.connected_clusters) or None
        "kind": s.kind
        "keys": s.keys if s.keys else CONTROL_PLANE_SECRET_KINDS[s.kind]
        "required": s.required if s.required else None
        "reason": s.reason if s.reason else None
        # Absent for a Secret, which keeps every existing record as it was.
        if s.object != "secret":
            "object": s.object
        # A store-delivered Secret says so and carries the source ESO reads, so
        # the shape can derive the namespace's read policy. Absent for a push
        # Secret, which keeps every existing record as it was.
        if s.delivery == "store":
            "delivery": "store"
            "source": _render_store_source(es_lib.cps_source(s))
    }
}

# Render a DNSRecord prerequisite. A render-time checklist entry (forge
# can't authoritatively verify external DNS); `target` projects null when
# unset (the expected value is often an ephemeral LB IP unknown at author
# time).
_render_dns_record = lambda r: DNSRecord -> any {
    {
        "host": r.host
        "type": r.type
        "target": r.target if r.target else None
        "reason": r.reason if r.reason else None
    }
}

_render_kubeconfig_secret = lambda k: KubeconfigSecret -> any {
    {
        "name": k.name
        "in_cluster": k.in_cluster
        "target_cluster": k.target_cluster
        "context_name": k.context_name
        "key": k.key
        "namespace": k.namespace if k.namespace else None
        "reachability": k.reachability
        "target_context": k.target_context if k.target_context else None
        "service_account": {
            "name": k.service_account.name
            "namespace": k.service_account.namespace
            "namespaces": k.service_account.namespaces
            "rules": [
                {
                    "api_groups": r.api_groups
                    "resources": r.resources
                    "verbs": r.verbs
                    "resource_names": r.resource_names
                } for r in k.service_account.rules
            ]
        } if k.service_account else None
    }
}

# crd — a minimal apiextensions/v1 CRD object (lib/crd.k), for a
# `forge.Manifests {objects = [...]}` entry.
crd = crd_lib.crd

# flux_chart(...) — Flux as a version-pinned forge.HelmChart (lib/flux.k), for
# a `Bundle.helm_charts` entry: ControlPlane's Flux Operator, pinned by digest,
# with a hardened FluxInstance riding it.
#
# Declared by a consumer that needs Flux for its OWN reasons — a control
# plane's hub, or a self-hosted cluster that pulls its desired state — so that
# `forge cluster up` sees a chart already providing Flux and installs no second
# one. Two Flux installs in one cluster collide on the same CRDs and the same
# `flux-system`.
flux_chart = flux_lib.flux_chart

# flux_placement_delivery_v1 / flux_namespace_bindings — the `delivery-v1` pool
# placement for flux_chart(placement = ...), and the per-namespace RoleBindings
# its default RBAC model (rbac = "namespaced") needs in every namespace that holds
# Flux objects (lib/flux.k).
flux_placement_delivery_v1 = flux_lib.flux_placement_delivery_v1
flux_namespace_bindings = flux_lib.flux_namespace_bindings

# FLUX_CHART_OCI / FLUX_CHART_VERSION / FLUX_NAMESPACE — the pinned Flux
# Operator chart reference, its version and Flux's namespace (lib/flux.k);
# FLUX_VERSION is the Flux minor its FluxInstance pins. Re-exported
# because FLUX_CHART_OCI is the SHARED-FLUX DETECTOR: a consumer declaring
# this ref is recognised as providing Flux, by reference rather than by the
# chart's freely-chosen name.
FLUX_CHART_OCI = flux_lib.FLUX_CHART_OCI
FLUX_CHART_VERSION = flux_lib.FLUX_CHART_VERSION
FLUX_NAMESPACE = flux_lib.FLUX_NAMESPACE
FLUX_CHART_NAME = flux_lib.FLUX_CHART_NAME
FLUX_VERSION = flux_lib.FLUX_VERSION
FLUX_INSTANCE_NAME = flux_lib.FLUX_INSTANCE_NAME
FLUX_OPERATOR_IMAGE = flux_lib.FLUX_OPERATOR_IMAGE
FLUX_RESOURCESET_SERVICE_ACCOUNT = flux_lib.FLUX_RESOURCESET_SERVICE_ACCOUNT
FLUX_DEPLOY_SERVICE_ACCOUNT = flux_lib.FLUX_DEPLOY_SERVICE_ACCOUNT
FLUX_RECONCILER_ROLE = flux_lib.FLUX_RECONCILER_ROLE
FLUX_SOURCE_ROLE = flux_lib.FLUX_SOURCE_ROLE
FLUX_PRIORITY_CLASS = flux_lib.FLUX_PRIORITY_CLASS
FLUX_RUNTIME_CLASS_GVISOR = flux_lib.FLUX_RUNTIME_CLASS_GVISOR

# flux_delivery_resourceset / flux_delivery_rbac — gitless Flux delivery
# through a flux-operator ResourceSet (lib/flux_delivery.k): the ResourceSet
# that renders FLUX_DELIVERY_TEMPLATE once per delivery-unit input, and the
# ServiceAccount, Role and RoleBinding it runs as. Go reads the same template
# as forge/pkg/fluxdelivery.Template.
flux_delivery_resourceset = flux_delivery_lib.flux_delivery_resourceset
flux_delivery_rbac = flux_delivery_lib.flux_delivery_rbac
FLUX_DELIVERY_TEMPLATE = flux_delivery_lib.FLUX_DELIVERY_TEMPLATE
FLUX_DELIVERY_API_VERSION = flux_delivery_lib.FLUX_DELIVERY_API_VERSION
FLUX_DELIVERY_SA = flux_delivery_lib.FLUX_DELIVERY_SA
FLUX_DELIVERY_PRUNE_ANNOTATION = flux_delivery_lib.FLUX_DELIVERY_PRUNE_ANNOTATION
FLUX_DELIVERY_PRUNE_DISABLED = flux_delivery_lib.FLUX_DELIVERY_PRUNE_DISABLED
FLUX_DELIVERY_RETIRE_ORPHAN = flux_delivery_lib.FLUX_DELIVERY_RETIRE_ORPHAN
FLUX_DELIVERY_RETIRE_TEARDOWN = flux_delivery_lib.FLUX_DELIVERY_RETIRE_TEARDOWN
FLUX_DELIVERY_INPUT_LABEL = flux_delivery_lib.FLUX_DELIVERY_INPUT_LABEL

# The self-hosted delivery (`Bundle.applier = "flux"`, lib/flux_delivery.k):
# the bootstrap chart forge adds to such an env, the per-env objects riding
# it, and the names they share with Go.
flux_delivery_chart = flux_delivery_lib.flux_delivery_chart
flux_delivery_self_hosted = flux_delivery_lib.flux_delivery_self_hosted
flux_delivery_namespace = flux_delivery_lib.flux_delivery_namespace
FLUX_DELIVERY_CHART_NAME = flux_delivery_lib.FLUX_DELIVERY_CHART_NAME
FLUX_DELIVERY_PRE_SA = flux_delivery_lib.FLUX_DELIVERY_PRE_SA
FLUX_DELIVERY_APPLY_SA = flux_delivery_lib.FLUX_DELIVERY_APPLY_SA
FLUX_DELIVERY_NONE_SA = flux_delivery_lib.FLUX_DELIVERY_NONE_SA
FLUX_DELIVERY_PULL_SECRET = flux_delivery_lib.FLUX_DELIVERY_PULL_SECRET
FLUX_DELIVERY_ENV_LABEL = flux_delivery_lib.FLUX_DELIVERY_ENV_LABEL

# target_arch — the GOARCH forge resolved for this build (lib/build.k).
#
# A ShellBuild's `cmd` is plain KCL that forge runs verbatim, so a command
# that cross-compiles reads the arch HERE rather than expecting forge to
# substitute a `${TARGETARCH}` token into its shell:
#
#     cmd = "docker buildx build --platform=linux/${forge.target_arch()} ."
target_arch = build_lib.target_arch

# test_jwks_manifests — top-level re-export of the lib builder so user
# code calls `forge.test_jwks_manifests(jwks, namespace, public_jwk)`
# inside a `forge.Manifests {objects = ...}` of Bundle.manifests. Emits ConfigMap + static-file Deployment + Service serving
# `/.well-known/jwks.json`.
#
# `public_jwk` is the derived PUBLIC JWK. The caller derives it from the
# ES256 private PEM (read from .env.<env>) via the plugin — the same
# pattern as resolve_port, so the plugin is imported in the USER's file
# and the forge module renders fine under a plugin-less `kcl run`:
#
#     import forge
#     import kcl_plugin.forge as plugin
#     _jwks = forge.TestJWKS { name = "auth-jwks", kid = "k1",
#                              private_key = forge.StoreRef { key = "JWKS_PEM" } }
#     _jwk  = plugin.derive_jwk(option("jwks_pem"), _jwks.kid, _jwks.alg)
#     manifests = forge.test_jwks_manifests(_jwks, "auth", _jwk)
test_jwks_manifests = lambda j: TestJWKS, namespace: str, public_jwk: any -> [any] {
    jwks_lib.test_jwks_manifests(j, namespace, public_jwk)
}

# render_gateway / render_certificate / render_http_route /
# render_grpc_route — top-level re-exports of the lib/gateway builders so
# a consumer can emit a Gateway API manifest on a SPECIFIC cluster
# without hand-reimplementing the ~90 lines of builder logic as raw
# dicts. Same pattern as test_jwks_manifests above: a one-line shim onto
# the internal lib function, exposed on the public `forge` namespace.
#
# Pin the manifest to one cluster in a multi-cluster env by setting
# `cluster` on the entity to the forge.Cluster INSTANCE — the builder
# denormalizes its `.context` and stamps `forge.dev/cluster: k3d-<name>`,
# which forge's deploy-time scoper routes to that cluster only:
#
#     import forge
#     _cp = forge.Cluster { name = "control-plane" }
#     _gw = forge.Gateway {
#         name = "cp-public", cluster = _cp
#         listeners = [forge.GatewayListener { name = "http", port = 80, protocol = "HTTP" }]
#     }
#     manifests = [forge.Manifests {objects = forge.render_gateway(_gw, "my-ns")}]
#
# render_http_route / render_grpc_route take the route plus the list of
# gateways (so the builder can resolve the parent listener + host) and
# the namespace, matching the internal signatures.
#
# `bundle` is OPTIONAL and only needed by a route whose backend is a
# `workload`: resolving one is a statement about where that workload runs
# in THIS env, so it reads the env. A route with a `service` backend needs
# no bundle, which is why this stayed a trailing default rather than a
# required fourth argument — and a workload-backed route called without it
# is refused with that explanation rather than rendering a wrong backend.
render_gateway = lambda gw: Gateway, namespace: str -> [any] {
    gw_lib.render_gateway(gw, namespace)
}

render_certificate = lambda gw: Gateway, namespace: str -> [any] {
    gw_lib.render_certificate(gw, namespace)
}

render_http_route = lambda route: HTTPRoute, gateways: [Gateway], namespace: str, bundle: any = Undefined -> [any] {
    gw_lib.render_http_route(route, gateways, namespace, bundle)
}

render_grpc_route = lambda route: GRPCRoute, gateways: [Gateway], namespace: str, bundle: any = Undefined -> [any] {
    gw_lib.render_grpc_route(route, gateways, namespace, bundle)
}



# Render a RuntimeClass as a node.k8s.io/v1 manifest. Cluster-scoped
# (no namespace). Forge labels every RuntimeClass with the standard
# managed-by/part-of so `kubectl get runtimeclasses -l
# app.kubernetes.io/managed-by=forge` is the canonical "what did
# forge create" query and the manifest-driven sweep can prune ones the
# Bundle no longer declares.
_render_runtime_class_manifest = lambda rc: RuntimeClass, namespace: str, part_of: str = "" -> any {
    {
        apiVersion = "node.k8s.io/v1"
        kind = "RuntimeClass"
        metadata = {
            name = rc.name
            # No `app.kubernetes.io/name`: an env-shared resource belongs to no
            # workload, which is what keeps it out of every `--target` group.
            # `part-of` still names the PROJECT (Bundle.project) so the release
            # selector finds it; it falls back to the namespace — the value
            # this label carried before there was a project to name — so a
            # Bundle that declares none renders byte-identically.
            labels = {
                "app.kubernetes.io/managed-by" = "forge"
                "app.kubernetes.io/part-of" = part_of if part_of else namespace
            }
        }
        handler = rc.handler
        if rc.overhead:
            overhead = rc.overhead
        if rc.scheduling:
            scheduling = rc.scheduling
    }
}

# Render a ConfigMap as a k8s manifest. The metadata.namespace
# defaults to the env-wide namespace when the caller hasn't pinned one
# explicitly on the schema. Placement is _manifests' job: it lands on the
# primary target unless `labels` already names a forge.dev/cluster.
_render_config_map_manifest = lambda cm: ConfigMap, namespace: str, part_of: str = "" -> any {
    {
        apiVersion = "v1"
        kind = "ConfigMap"
        metadata = {
            name = cm.name
            namespace = cm.namespace if cm.namespace else namespace
            # Same env-shared shape as RuntimeClass above: no workload `name`,
            # and `part-of` names the project with the historical namespace as
            # its fallback. User labels still win on key conflict.
            labels = {
                "app.kubernetes.io/managed-by" = "forge"
                "app.kubernetes.io/part-of" = part_of if part_of else namespace
            } | cm.labels
            if cm.annotations:
                annotations = cm.annotations
        }
        data = cm.data
    }
}
