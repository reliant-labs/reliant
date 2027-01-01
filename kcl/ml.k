"""
Forge KCL — the ML stack of a cluster you run
(docs/proposals/ml-workloads.md §3.1).

    forge.MLStack                 the ML components one cluster declares, any subset: one per cluster
    forge.Adopt                   a component that is already there: forge reads it
    forge.Install                 a component forge installs, from a pinned chart
    forge.Accelerators            one accelerator vendor on the cluster
    forge.RecommendationDecision  a dismissed recommendation, reasoned and expiring
    forge.Remediation             opt-in node remediation for the cluster's runs (recommend)
    forge.RemediationRule         one trigger and the actions it proposes
    forge.Spares                  hot spare nodes: Kueue placeholders or tainted standby nodes

The policy the types encode: discover, then adopt, then install only what is
missing. `forge ml discover` reads the cluster with your kube context
(read-only) and proposes this declaration; you review it and commit it.
Every component slot is `forge.Adopt` (an inventory assertion about what
already runs, never touched), `forge.Install` (a pinned chart forge
delivers, in the env's bundle or as a bootstrap chart, and labels as its
own), or absent. Every slot is optional: a stack declares any subset, one
component included, and renders only what it declares. A kind is never
both, never installed twice, and never installed when discovery found one
running: two DCGM exporters on one node break each other's profiling
counters.

A stack declares what runs, not how it is scraped. Scraping a component,
adopted or installed, is a plain `Observability.telemetry` entry
(kcl/telemetry.k), like any system forge did not build:

    observability = forge.Observability {telemetry = [forge.Telemetry {
        service_name = "dcgm-exporter", scope = "platform", cluster = "<kube context>"
        namespaces = ["gpu-operator"], selector = {"app": "nvidia-dcgm-exporter"}
        metrics = [forge.MetricsScrape {port = 9400, allow = "DCGM_FI_DEV_GPU_UTIL|DCGM_FI_DEV_FB_USED"}]
    }]}

forge's node agent collects such an entry. A cluster gets the agent when a
forge workload runs there; a stack's cluster with none gets it only when a
forge.NodeAgent in `Observability.node_agents` targets it (kcl/schema.k
NodeAgent; the stack's own ClusterTarget will do), because the agent makes
the cluster one the env deploys to. `forge env render` warns for an entry
that scrapes a cluster no agent runs on (output.uncollected_telemetry): it
is not collected.

The scrape fields of forge.Adopt and forge.Install (`selector`, `port`,
`allow`, `service_name`) are deprecated in v1.14.0 and still work exactly
as in v1.13.0: they lower to a derived Telemetry named ml-<kind>, and
`forge env render` warns for each component that sets them. Removal only
in a future major.

forge ships no per-vendor preset here. Every vendor fact (the DCGM metric
allow list, an exporter's port and labels) is the author's data, which
`forge ml discover` writes into the env's own file, beside the declaration
it describes.

An env that declares no stack renders exactly as before.

Splitting the stack into its own file: discover writes it to
`deploy/kcl/<env>/ml.k`, beside main.k, and main.k wires it:

    # deploy/kcl/prod/ml.k
    import forge
    ml_stacks = [forge.MLStack {...}]

    # deploy/kcl/prod/main.k
    import forge
    import .ml
    output = forge.render(forge.Bundle {
        ...
        ml_stacks = ml.ml_stacks
    })

It renders whether forge is handed main.k or the env directory
(internal/kclrender sibling_import_eval_test.go). Given the directory, every
.k in it is one package, so `ml_stacks` also appears beside `output` in the
raw document; forge reads only `output`.
"""

import json
import regex

# A component kind: a known component id ("dcgm-exporter", "kueue",
# "node-problem-detector") or one of your own, as an RFC-1123 label.
_ML_KIND_RE: str = r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"
# A recommendation rule id (pkg/mlrecs), e.g. "kubelet-tracing-off".
_ML_RULE_ID_RE: str = r"^[a-z0-9]+(-[a-z0-9]+)*$"
# A Prometheus exposition name: what an Adopt `allow` entry names.
_ML_METRIC_RE: str = r"^[a-zA-Z_:][a-zA-Z0-9_:]*$"

# Kinds forge never installs unless the author states why: the Install check
# refuses them without a `reason`. Ray (KubeRay) is adopt-only by policy: it
# is a whole platform with its own scheduler, and forge installs a team's
# queue and training defaults (Kueue + JobSet, Kubeflow Trainer) instead.
_ML_ADOPT_ONLY: [str] = ["kuberay"]

# The extended resource each vendor's device plugin advertises, the default
# of Accelerators.resource. "generic" has none: it names its own.
ML_ACCELERATOR_RESOURCES: {str:str} = {
    "nvidia": "nvidia.com/gpu"
    "amd": "amd.com/gpu"
    "tpu": "google.com/tpu"
    "neuron": "aws.amazon.com/neuroncore"
    "gaudi": "habana.ai/gaudi"
}

# The service.name prefix of a component's derived scrape (the deprecated
# Adopt/Install scrape fields).
ML_SERVICE_PREFIX: str = "ml-"
# The label value forge stamps as forge.dev/component on every object an
# Install renders: ML_COMPONENT_PREFIX + kind.
ML_COMPONENT_PREFIX: str = "ml-"

type MLComponent = Adopt | Install

schema Adopt:
    """A component already running on the cluster, which forge reads and
    never touches: no upgrade, no reconfiguration, no ownership.

        # found by forge ml discover, 2026-11-25: dcgm-exporter 3.3.9 via GPU Operator v24.9
        metrics = forge.Adopt {kind = "dcgm-exporter", namespace = "gpu-operator", version = "3.3.9"}
        queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

    It is an inventory assertion, which tools compare against what the
    cluster runs, and it lowers to nothing in the cluster. Scraping it is
    an `Observability.telemetry` entry of its own (see the module header).

    Deprecated (v1.14.0): `selector`, `port`, `allow` and `service_name`.
    Declare the scrape as a forge.Telemetry entry in Observability.telemetry
    instead; removal only in a future major. Until then they work as in
    v1.13.0, and `forge env render` warns for each component that sets them:
    with a `selector` and a `port` it lowers to a forge.Telemetry scrape in
    the env's observability (the Observability.telemetry semantics:
    service_name `ml-<kind>`, suffixed with the cluster when the env has
    several stacks, scope "platform", the stack's cluster, `namespaces =
    [namespace]`, one MetricsScrape on `port` keeping only `allow`). That
    happens only when the env's observability is on. A Telemetry the env
    declares itself with the same service_name replaces it: that is how a
    scrape gets a path, an interval or dashboards of your own.

    `allow` is the author's data, never a forge preset: the names you draw
    and alert on, which `forge ml discover` writes from the exporter version
    it found. A scrape without it keeps every name.
    """
    # The component, as a known id ("dcgm-exporter", "gpu-operator",
    # "kueue", "kserve", "kube-state-metrics") or one of your own.
    kind: str
    # Where it runs (unset: any namespace the selector matches). Defaulted
    # to None, not left Undefined: an unset attribute would resolve to the
    # package's `namespace` helper (base.k) inside the check block.
    namespace?: str = None
    # Deprecated (v1.14.0): declare the scrape as a forge.Telemetry entry in
    # Observability.telemetry; removal only in a future major. Pod labels
    # that must ALL match: what to scrape.
    selector?: {str:str}
    # Deprecated (v1.14.0), as selector. The metrics port on the matched
    # pods (needs `selector`).
    port?: int
    # Deprecated (v1.14.0), as selector. The exposition names the scrape
    # keeps (needs `port`).
    allow: [str] = []
    # What discovery found running. Informational.
    version?: str
    # A note for reviewers.
    note?: str
    # Deprecated (v1.14.0), as selector. The scrape's service.name, instead
    # of ml-<kind>[-<cluster>]: for two scraped adoptions of one kind (two
    # Prometheus installs).
    service_name?: str

    check:
        regex.match(kind, _ML_KIND_RE), \
            "Adopt.kind '${kind}' must be an RFC-1123 label (a component id such as dcgm-exporter)"
        not namespace or regex.match(namespace, _ML_KIND_RE), \
            "Adopt '${kind}'.namespace '${namespace}' must be an RFC-1123 label"
        not selector or all k, v in selector { k and v }, \
            "Adopt '${kind}'.selector keys and values must be non-empty"
        not port or selector, \
            "Adopt '${kind}' sets port = ${port} without a selector: the port is scraped on the pods a selector matches. Add selector = {\"<label>\": \"<value>\"}, or drop port to declare the component without scraping it"
        typeof(port) != "int" or 0 < port <= 65535, \
            "Adopt '${kind}'.port must be 1-65535"
        not allow or port, \
            "Adopt '${kind}' sets allow without a port: allow filters a scrape. Add selector and port, or drop allow"
        all m in allow { regex.match(m, _ML_METRIC_RE) }, \
            "Adopt '${kind}'.allow names ${[m for m in allow if not regex.match(m, _ML_METRIC_RE)]}, which are not Prometheus metric names"
        not service_name or port, \
            "Adopt '${kind}' sets service_name without a port: only a scraped adoption has a service.name"
        not service_name or regex.match(service_name, _TEL_NAME_RE), \
            "Adopt '${kind}'.service_name '${service_name}' must match ${_TEL_NAME_RE}"

schema Install:
    """A component forge installs because the cluster lacks it, from a pinned
    upstream chart.

        node_health = forge.Install {
            kind = "node-problem-detector"
            chart = forge.HelmChart {
                name = "node-problem-detector", repo = "https://charts.deliveryhero.io/"
                chart = "node-problem-detector", version = "2.3.14"
                namespace = "forge-ml", delivery = "bundle"
            }
        }
        queue = forge.Install {
            kind = "kueue"
            chart = forge.HelmChart {
                name = "kueue", oci = "oci://registry.k8s.io/kueue/charts/kueue"
                version = "0.14.4", namespace = "kueue-system"   # delivery "bootstrap" (the default)
            }
        }

    It lowers to that HelmChart on the stack's cluster (`cluster` defaults to
    the stack's), delivered the way the chart's `delivery` says:

      * "bundle", for a chart that owns no CRDs (node-problem-detector,
        dcgm-exporter, Spegel): rendered with `helm template --skip-crds` at
        build time into the env's bundle and reconciled by the env's
        delivery (the hub's Flux), which prunes it when the Install leaves the
        file. forge creates no Namespace for a bundle chart, so the lowering
        renders the chart's Namespace itself (labelled with the component
        owner, never pruned: deleting a namespace deletes everything in it),
        unless the env already renders or declares it.
      * "bootstrap", for an operator with CRDs (Kueue, JobSet, Kubeflow
        Trainer): applied with `forge env deploy <env> --target <chart name>`
        and kept out of the bundle, so a bundle prune can never delete its
        CRDs and every object made from them. forge creates the chart's
        Namespace, and applies the CRDs the chart TEMPLATES first, waiting
        until they are Established. A chart that ships its CRDs in its
        `crds/` directory instead gets none applied (`--skip-crds`): declare
        them in a forge.Manifests group, or pick a chart that templates them.

    On both paths every object the chart renders is labelled
    `forge.dev/component-owner = <project>.<env>` and
    `forge.dev/component = ml-<kind>`, so discovery tells forge's installs
    from the cluster's own.

    Scraping what it installed is an `Observability.telemetry` entry, as
    for an adopted component (`namespaces = [<chart namespace>]`).
    Deprecated (v1.14.0), still working: `selector`, `port` and `allow`
    scrape what it installed exactly as on a forge.Adopt (`namespaces =
    [chart.namespace]`), and `forge env render` warns; removal only in a
    future major.

    Kinds in the adopt-only set (KubeRay) are refused unless `reason` says
    why this cluster needs forge to install one.
    """
    kind: str
    chart: HelmChart
    # Why forge installs it: required for an adopt-only kind (kuberay).
    reason?: str
    # Deprecated (v1.14.0): declare the scrape as a forge.Telemetry entry in
    # Observability.telemetry; removal only in a future major. Pod labels
    # that must ALL match: what to scrape (as on forge.Adopt).
    selector?: {str:str}
    # Deprecated (v1.14.0), as selector. The metrics port on the matched
    # pods (needs `selector`).
    port?: int
    # Deprecated (v1.14.0), as selector. The exposition names the scrape
    # keeps (needs `port`).
    allow: [str] = []
    # Deprecated (v1.14.0), as selector. The scrape's service.name, instead
    # of ml-<kind>[-<cluster>].
    service_name?: str

    check:
        regex.match(kind, _ML_KIND_RE), \
            "Install.kind '${kind}' must be an RFC-1123 label (a component id such as node-problem-detector)"
        chart.delivery != "bundle" or (not chart.patches and not chart.manifests), \
            "Install '${kind}': chart '${chart.name}' sets patches or manifests, which a delivery 'bundle' chart does not apply. Use the chart's values, Bundle.overrides for a field its values do not reach, or delivery = \"bootstrap\""
        kind not in _ML_ADOPT_ONLY or (reason and reason.strip()), \
            "Install of kind '${kind}' is refused: ${kind} (Ray) is adopt-only by policy, so forge never installs it by default. Adopt the one the cluster runs with forge.Adopt {kind = \"${kind}\"}, or state why forge must install it: reason = \"<why this cluster needs it>\""
        not selector or all k, v in selector { k and v }, \
            "Install '${kind}'.selector keys and values must be non-empty"
        not port or selector, \
            "Install '${kind}' sets port = ${port} without a selector: the port is scraped on the pods a selector matches. Add selector = {\"<label>\": \"<value>\"}, or drop port"
        typeof(port) != "int" or 0 < port <= 65535, \
            "Install '${kind}'.port must be 1-65535"
        not allow or port, \
            "Install '${kind}' sets allow without a port: allow filters a scrape. Add selector and port, or drop allow"
        all m in allow { regex.match(m, _ML_METRIC_RE) }, \
            "Install '${kind}'.allow names ${[m for m in allow if not regex.match(m, _ML_METRIC_RE)]}, which are not Prometheus metric names"
        not service_name or port, \
            "Install '${kind}' sets service_name without a port: only a scraped component has a service.name"
        not service_name or regex.match(service_name, _TEL_NAME_RE), \
            "Install '${kind}'.service_name '${service_name}' must match ${_TEL_NAME_RE}"

schema Accelerators:
    """One accelerator vendor on the cluster.

        accelerators = [forge.Accelerators {
            vendor = "nvidia"
            metrics = forge.Adopt {kind = "dcgm-exporter", namespace = "gpu-operator"}
        }]

    `resource` is the extended resource the vendor's device plugin
    advertises: nvidia.com/gpu, amd.com/gpu, google.com/tpu,
    aws.amazon.com/neuroncore or habana.ai/gaudi by default; a "generic"
    vendor names its own. `metrics` is the vendor's exporter, adopted or
    installed. `node_selector` narrows the nodes that carry it.
    """
    vendor: "nvidia" | "amd" | "tpu" | "neuron" | "gaudi" | "generic"
    resource?: str = ML_ACCELERATOR_RESOURCES[vendor] if vendor in ML_ACCELERATOR_RESOURCES else None
    metrics?: MLComponent
    node_selector?: {str:str}

    check:
        resource, \
            "Accelerators vendor = \"${vendor}\" needs resource: the extended resource its device plugin advertises (e.g. \"example.com/npu\")"
        not node_selector or all k, v in node_selector { k and v }, \
            "Accelerators '${vendor}'.node_selector keys and values must be non-empty"

schema RecommendationDecision:
    """A recommendation you dismissed, with the claim a reviewer can check and
    an expiry: past `expires` the recommendation shows again.

        forge.RecommendationDecision {
            id = "kubelet-tracing-off", decision = "dismiss"
            reason = "GKE does not expose kubelet tracing config", expires = "2027-06-01"
        }

    It lowers to nothing in the cluster; the recommendation rules read it
    (pkg/mlrecs). Accepting a recommendation needs no record: the accepted
    fix is the declaration.
    """
    # The rule's id.
    id: str
    decision: "dismiss" = "dismiss"
    reason: str
    # YYYY-MM-DD: a dismissal is time-boxed, never open-ended.
    expires: str

    check:
        regex.match(id, _ML_RULE_ID_RE), \
            "RecommendationDecision.id '${id}' must be a rule id (lowercase words joined by '-', e.g. kubelet-tracing-off)"
        reason.strip() != "", \
            "RecommendationDecision '${id}' needs a reason: the claim a reviewer can check"
        regex.match(expires, _DELIVERY_DATE_RE), \
            "RecommendationDecision '${id}'.expires '${expires}' must be a YYYY-MM-DD date: a dismissal is time-boxed, it cannot be open-ended"

# The remediation triggers and actions this release accepts, and the later
# slices of docs/proposals/ml-remediation.md that own the rest (none now:
# the *_LATER maps stay so a future slice's values are refused by name).
_ML_REMEDIATION_ON: [str] = ["gpu_error", "node_lost", "hang", "straggler", "loss_spike"]
_ML_REMEDIATION_ON_LATER: {str:str} = {}
_ML_REMEDIATION_DO: [str] = ["cordon_node", "replace", "resume", "restart_workers", "dump", "rewind"]
_ML_REMEDIATION_DO_LATER: {str:str} = {}
# The node triggers (a node's state) and the actions only a run trigger
# (a control-plane run finding) takes, and the node actions a hang, which
# names no node, cannot.
_ML_REMEDIATION_NODE_ON: [str] = ["gpu_error", "node_lost"]
_ML_REMEDIATION_RUN_ONLY_DO: [str] = ["restart_workers", "dump"]
_ML_REMEDIATION_NODE_DO: [str] = ["cordon_node", "replace"]
# A remediation duration: digits and s, m or h, e.g. "90s", "1h30m".
_ML_REMEDIATION_DURATION_RE: str = r"^([0-9]+[smh])+$"
# max_cordoned: a percentage of a pool ("10%") or a node count ("2").
_ML_REMEDIATION_MAX_CORDONED_RE: str = r"^([0-9]|[1-9][0-9]|100)%$|^[0-9]+$"
# A notify entry: a receiver NAME, as AlertRoute.receiver (kcl/schema.k).
_ML_RECEIVER_RE: str = r"^[a-z][a-z0-9_-]{0,62}$"

schema RemediationRule:
    """What forge remediation proposes when one trigger fires on a node of
    the stack's cluster.

        forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
        forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], after = "5m", approve = True}
        forge.RemediationRule {on = "hang", do = ["dump", "restart_workers", "resume"], after = "2m"}
        forge.RemediationRule {on = "straggler", do = ["replace", "resume"], after = "15m"}
        forge.RemediationRule {on = "loss_spike", do = ["rewind"], skip_data = True}

    `on` is the trigger: "gpu_error" (a GPU health condition, a lost
    accelerator, or a control-plane XID finding on the node), "node_lost"
    (the node is not Ready), "hang" (a control-plane run-stalled or
    hang-detected finding: no step for stall_factor times the trailing
    median, or a missed rank heartbeat), "straggler" (a control-plane
    straggler-rank finding naming a rank, its pod and node) or "loss_spike"
    (a control-plane loss-spike finding naming a run and the step). `do` is
    the actions, in order: "cordon_node", "replace" (the run's pods on the
    node are rescheduled; on a straggler, its node is cordoned first),
    "resume" (the run restarts from its last checkpoint), "restart_workers"
    (the pods of the run's current attempt are deleted, so JobSet restarts
    it), "dump" (a flight-recorder dump is requested: record-only, an Event
    on each of the run's pods; the executor never execs into a pod) and
    "rewind" (only on loss_spike, and alone: a new attempt from the run's
    newest checkpoint the training-run ledger published before the spike,
    recorded and fenced on the ledger first; the run's workers restart with
    FORGE_RESUME_FROM from the ConfigMap forge-rewind-<JobSet name>, which
    the run's pod template loads with `envFrom: [{configMapRef: {name: ...,
    optional: true}}]`). restart_workers and dump take a run trigger; a hang
    names no node, so takes neither cordon_node nor replace. `skip_data`
    (rewind only) skips the data of the steps between that checkpoint and
    the spike (FORGE_SKIP_DATA). `after` is how long the trigger must hold
    first ("" = at once); `approve` holds each action for a person's
    approval before `act` carries it out. A rule that rewinds defaults to
    approve = True (a rewind changes the order of the training data, so a
    person sees it first); declare approve = False to rewind at once. Every
    trigger and action of docs/proposals/ml-remediation.md has landed.
    """
    on: str
    do: [str]
    after: str = ""
    # None: True for a rule that rewinds, else False.
    approve?: bool = None
    skip_data: bool = False

    check:
        on not in _ML_REMEDIATION_ON_LATER, \
            "RemediationRule on = \"${on}\" ships in slice ${_ML_REMEDIATION_ON_LATER[on] if on in _ML_REMEDIATION_ON_LATER else ''} of docs/proposals/ml-remediation.md; this release accepts on = ${_ML_REMEDIATION_ON}"
        on in _ML_REMEDIATION_ON or on in _ML_REMEDIATION_ON_LATER, \
            "RemediationRule on = \"${on}\" is not a trigger: use one of ${_ML_REMEDIATION_ON}"
        len(do) > 0, \
            "RemediationRule '${on}' has an empty do: list the actions it proposes, e.g. [\"cordon_node\", \"replace\", \"resume\"], or drop the rule"
        len([d for d in do if d in _ML_REMEDIATION_DO_LATER]) == 0, \
            "RemediationRule '${on}' do ${[d + ' (slice ' + _ML_REMEDIATION_DO_LATER[d] + ')' for d in do if d in _ML_REMEDIATION_DO_LATER]} ships in a later slice of docs/proposals/ml-remediation.md; this release accepts do = ${_ML_REMEDIATION_DO}"
        len([d for d in do if d not in _ML_REMEDIATION_DO and d not in _ML_REMEDIATION_DO_LATER]) == 0, \
            "RemediationRule '${on}' do names ${[d for d in do if d not in _ML_REMEDIATION_DO and d not in _ML_REMEDIATION_DO_LATER]}, which are not actions: use ${_ML_REMEDIATION_DO}"
        on not in _ML_REMEDIATION_NODE_ON or len([d for d in do if d in _ML_REMEDIATION_RUN_ONLY_DO]) == 0, \
            "RemediationRule '${on}' do ${[d for d in do if d in _ML_REMEDIATION_RUN_ONLY_DO]} acts on a run trigger (hang, straggler), not on a node trigger"
        on != "hang" or len([d for d in do if d in _ML_REMEDIATION_NODE_DO]) == 0, \
            "RemediationRule 'hang' do ${[d for d in do if d in _ML_REMEDIATION_NODE_DO]} needs a node; a hang names a run, not a node: use restart_workers"
        len(_duplicates(do)) == 0, \
            "RemediationRule '${on}' lists action ${_duplicates(do)} twice: name each action once"
        not after or regex.match(after, _ML_REMEDIATION_DURATION_RE), \
            "RemediationRule '${on}'.after '${after}' must be a duration of s, m or h (e.g. \"5m\"), or empty for at once"
        on != "loss_spike" or do == ["rewind"], \
            "RemediationRule 'loss_spike' do ${do}: a loss spike's only action is [\"rewind\"] (it restarts the run's workers itself)"
        on == "loss_spike" or "rewind" not in do, \
            "RemediationRule '${on}' do rewind: a rewind needs a loss spike's step, so only on = \"loss_spike\" rewinds"
        not skip_data or "rewind" in do, \
            "RemediationRule '${on}' skip_data: skip_data is a rewind's, and this rule does not rewind"

schema RemediationExecutor:
    """The in-cluster executor of a forge.Remediation block
    (docs/proposals/ml-remediation.md §2): `cmd/forge-ml-remediator`, a
    two-replica, leader-elected Deployment that plans with live cluster
    state and reports to the control plane. Set on `Remediation.executor`.

        executor = forge.RemediationExecutor {
            image = forge.ML_REMEDIATOR_IMAGE   # this forge release's, or a mirror of it
            namespace = "forge-ml-remediation"
            org_id = "org_123"   # required with a control_plane
        }

    In `recommend` it holds read-only permissions and writes nothing but
    Kubernetes Events and its leader-election Lease. It renders only where
    `image` is named: forge never picks one, so upgrading forge starts no
    executor. `forge.ML_REMEDIATOR_IMAGE` is the image of this forge release,
    pinned by digest and moved by a forge upgrade. `forge env render` and
    `forge env deploy` warn for a policy whose executor names none.
    `resources` is a Kubernetes container `resources` value.

    `credential` is how it authenticates to the control plane (decision R3
    of docs/proposals/ml-remediation.md):

      * "federated" (the default): it exchanges its projected
        ServiceAccount token for a short-lived ml:remediate token, verified
        against the issuer `forge cloud cluster connect --issuer` registered.
        No secret is stored in the cluster.
      * "key": for a cluster whose issuer cannot be registered. The control
        plane delivers an ml:remediate key bound to the connected cluster
        as the Secret `forge-ml-remediator-key` in the executor's namespace,
        through the connect delivery grant, and renews it. forge lists it as
        a derived forge.ControlPlaneSecret (kind ml_remediate_key), so the
        stack's cluster must be a connected cluster and the Bundle must
        declare `control_plane`. The key is stored in the cluster and its
        renewal depends on the control plane reaching it.
    """
    image: str = ""
    # The control-plane organization id the executor names in its token
    # exchange (FORGE_ORG_ID). forge cannot know it at render time (the org
    # is a property of a credential, not of the declaration), so it is
    # declared here; `forge cloud cluster list --json` shows it. Required
    # when the Bundle declares a control_plane: the exchange refuses an
    # executor that names no org.
    org_id: str = ""
    namespace: str = "forge-ml-remediation"
    credential: "federated" | "key" = "federated"
    replicas: int = 2
    resources: {str:any} = {
        requests = {cpu = "50m", memory = "64Mi"}
        limits = {memory = "256Mi"}
    }

    check:
        regex.match(namespace, _ML_KIND_RE) and len(namespace) <= 63, \
            "RemediationExecutor namespace '${namespace}' must be a namespace name (an RFC-1123 label)"
        replicas >= 1, "RemediationExecutor replicas ${replicas} must be at least 1 (two give a standby; leader election keeps one actor)"
        not image or not image.startswith("http"), "RemediationExecutor image '${image}' is an image reference, not a URL"

schema Remediation:
    """Opt-in node remediation for the runs on the stack's cluster
    (docs/proposals/ml-remediation.md). Set on `MLStack.remediation`.

        remediation = forge.Remediation {
            namespaces = ["research"]             # the runs it considers; [] = every namespace
            rules = [
                forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
                forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], approve = True}
            ]
            max_actions_per_hour = 6
            max_cordoned = "10%"
            notify = ["reliant-inapp", "training-oncall"]   # receiver names (Observability.alerts)
        }

    `mode` is "recommend" (the default), "act" or "off". In `recommend` forge only
    proposes: `forge ml remediation plan` reads the cluster and prints each
    action it would take, with its evidence and the kubectl commands, and
    changes nothing. "off" keeps the policy declared but proposes nothing.
    "act" carries the actions out (gpu_error and node_lost; cordon_node,
    replace by deleting the run's pods on the node, resume by checking the
    next attempt started; loss_spike: rewind, fenced on the training-run
    ledger first, then the run's ConfigMap forge-rewind-<JobSet> and its
    pods deleted), within max_actions_per_hour, halting at the cap
    until a person resumes it; a rule with approve = True waits for a
    person's approval of each action. act needs `namespaces` (the executor
    gets a Role in each: delete pods, patch JobSets, create, patch and
    delete ConfigMaps) and renders the
    ClusterRole forge-ml-remediation-act (patch nodes) and the
    ValidatingAdmissionPolicy forge-ml-remediation, which admits only a
    cordon and forge.dev/ annotations and taints on a Node, the deletion
    of a Job or JobSet pod, the forge.dev/remediation annotation on a
    JobSet, and a rewind's ConfigMap (named forge-rewind-*, labelled
    forge.dev/component=ml-rewind, the FORGE_RESUME_FROM, FORGE_RESUME_ATTEMPT,
    FORGE_SKIP_DATA and FORGE_REWIND_ACTION keys only). Both are new names, so a hub-converged env's apply is refused
    by the cluster until the owner re-runs `forge cluster connect`: that
    re-run (read it first with --dry-run) is the explicit grant. In every mode but "off" it renders the in-cluster
    executor where `executor` is a forge.RemediationExecutor that names its
    `image` (without one forge warns and renders none; `executor = False`
    says none is wanted), which plans with live cluster state and reports proposals to
    the control plane, holding read-only permissions (the ClusterRole
    forge-ml-remediation-observe) and writing nothing but Kubernetes Events
    and its Lease. It also renders one ConfigMap,
    `forge-ml-remediation` in the stack's ClusterTarget namespace on its
    cluster (labelled `forge.dev/component: ml-remediation`), whose
    `policy.json` is the output.ml_remediation entry below. The control
    plane reads it from the env's recorded bundle. The namespace is
    rendered (never pruned) only when the env does not already render or
    declare it, as for a bundle Install.

    Declared with nothing else, the block proposes for every namespace with
    the default rules (gpu_error: cordon_node, replace, resume; node_lost:
    replace, resume), at most 6 actions an hour, never cordoning more than
    10% of a node pool (nor its last schedulable node). `queues` narrows the
    runs by Kueue queue (`kueue.x-k8s.io/queue-name`). `gpu_conditions` are
    the node conditions that mean a bad GPU when "True" (a trailing `*` is
    a prefix); EKS's AcceleratedHardwareReady = "False" counts as well.
    `signal_max_age` is how old a control-plane finding may be to trigger.
    `notify` names alert receivers, as AlertRoute.receiver does, never a
    channel, URL or key.

    Rendered as `output.ml_remediation`, one entry per stack that declares
    it, the `forge.dev/ml-remediation/v1` policy document (pkg/mlremediate
    decodes it):

        {
          "schema": "forge.dev/ml-remediation/v1",
          "cluster": "<the stack's kube context>",
          "mode": "off" | "recommend",
          "namespaces": [...], "queues": [...], "gpu_conditions": [...],
          "rules": [{"on", "do": [...], "after", "approve"}],
          "max_actions_per_hour": 6, "max_cordoned": "10%",
          "signal_max_age": "10m", "notify": [...]
        }

    Every key is always present (empty when unset); keys are only ever added.
    """
    mode: str = "recommend"
    namespaces: [str] = []
    queues: [str] = []
    gpu_conditions: [str] = ["GPUProblem", "NvidiaXid*"]
    rules: [RemediationRule] = [
        RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
        RemediationRule {on = "node_lost", do = ["replace", "resume"]}
    ]
    max_actions_per_hour: int = 6
    max_cordoned: str = "10%"
    signal_max_age: str = "10m"
    notify: [str] = []
    # The in-cluster executor: a forge.RemediationExecutor that names its
    # image renders in every mode but "off". True (the default) names none,
    # so it renders nothing and forge warns; False says none is wanted
    # (proposals then come from the control plane's planner alone). In an env
    # that declares a control_plane the executor reports to it, which needs
    # its org_id.
    executor: RemediationExecutor | bool = True

    check:
        mode in ["off", "recommend", "act"], \
            "Remediation mode = \"${mode}\" must be \"recommend\", \"act\" or \"off\""
        mode != "act" or len(namespaces) > 0, \
            "Remediation mode = \"act\" needs namespaces: the executor deletes and marks runs only in the training namespaces you declare (a Role in each), never cluster-wide. Add namespaces = [\"<ns>\", ...]"
        mode != "act" or len(rules) > 0, \
            "Remediation mode = \"act\" declares no rules: there is nothing to carry out. Add a forge.RemediationRule, or declare recommend"
        mode != "act" or typeof(executor) == "RemediationExecutor" or executor, \
            "Remediation mode = \"act\" with executor = False: act is carried out by the in-cluster executor. Drop executor = False, or declare recommend"
        len(_duplicates([r.on for r in rules])) == 0, \
            "Remediation declares rules for ${_duplicates([r.on for r in rules])} twice: one forge.RemediationRule per trigger. Merge them"
        max_actions_per_hour >= 0, \
            "Remediation max_actions_per_hour ${max_actions_per_hour} must be 0 or more (0 proposes nothing)"
        regex.match(max_cordoned, _ML_REMEDIATION_MAX_CORDONED_RE), \
            "Remediation max_cordoned '${max_cordoned}' must be a percentage of a node pool (\"10%\") or a node count (\"2\")"
        regex.match(signal_max_age, _ML_REMEDIATION_DURATION_RE), \
            "Remediation signal_max_age '${signal_max_age}' must be a duration of s, m or h (e.g. \"10m\")"
        all n in notify { regex.match(n, _ML_RECEIVER_RE) and not regex.match(n, _ALERT_SECRET_RE) }, \
            "Remediation notify ${[n for n in notify if not regex.match(n, _ML_RECEIVER_RE) or regex.match(n, _ALERT_SECRET_RE)]} must be receiver NAMES (lowercase letters, digits, '-' and '_'), never a URL, a channel or a key: declare a forge.AlertReceiver and name it; its secret is entered in the control plane console"
        all n in namespaces { regex.match(n, _ML_KIND_RE) }, \
            "Remediation namespaces ${[n for n in namespaces if not regex.match(n, _ML_KIND_RE)]} must be namespace names (RFC-1123 labels)"
        all c in gpu_conditions { c.strip() != "" }, \
            "Remediation gpu_conditions entries must be non-empty node condition types"

# The stacks whose remediation policy renders a ConfigMap: declared, and
# not mode "off".
_ml_remediation_stacks = lambda stacks: [any] -> [any] {
    [s for s in stacks if s.remediation and s.remediation.mode != "off"]
}

# The executor of a remediation stack: its RemediationExecutor, or None when
# it is not rendered (mode off, executor = False, or none that names an
# image). ML_REMEDIATOR_IMAGE is never a fallback: a forge upgrade that pins
# an image must not start an executor in an env that asked for none.
_ml_remediation_executor = lambda s: any -> any {
    _e = s.remediation.executor if typeof(s.remediation.executor) == "RemediationExecutor" else None
    _e if _e and _e.image and s.remediation.mode != "off" else None
}

# The stacks whose executor renders.
_ml_remediation_executor_stacks = lambda stacks: [any] -> [any] {
    [s for s in _ml_remediation_stacks(stacks) if _ml_remediation_executor(s)]
}

# The remediation stacks that leave the executor on and name no image, so none
# renders (output.ml_remediation_no_executor, which forge env render and env
# deploy warn for). `cp` is whether the env declares a control plane, whose
# token exchange needs the executor's org_id.
_ml_remediation_no_executor = lambda stacks: [any], cp: bool -> [any] {
    [{
        "cluster": s.cluster.cluster
        "mode": s.remediation.mode
        "needs_org_id": cp and not (typeof(s.remediation.executor) == "RemediationExecutor" and s.remediation.executor.org_id.strip())
        "image": ML_REMEDIATOR_IMAGE
    } for s in _ml_remediation_stacks(stacks) if s.remediation.executor and not _ml_remediation_executor(s)]
}

# The executor's delivered key (credential = "key"; R3 b), one per stack whose
# executor renders with it: the Secret its Deployment mounts (optional) at
# the key directory, listed as a derived forge.ControlPlaneSecret so the
# control plane delivers it and connect's delivery grant names it.
ML_REMEDIATOR_KEY_SECRET: str = "forge-ml-remediator-key"
_ml_remediation_cps = lambda stacks: [any] -> [ControlPlaneSecret] {
    [ControlPlaneSecret {
        name = ML_REMEDIATOR_KEY_SECRET
        cluster = s.cluster
        namespace = _ml_remediation_executor(s).namespace
        kind = ML_REMEDIATE_KEY_KIND
        reason = "the ML remediation executor's ml:remediate key (credential = \"key\")"
    } for s in _ml_remediation_executor_stacks(stacks or []) if _ml_remediation_executor(s).credential == "key"]
}

# The ConfigMap name and component label of a remediation policy.
ML_REMEDIATION_CONFIG_MAP: str = "forge-ml-remediation"
ML_REMEDIATION_COMPONENT: str = "ml-remediation"

# One ConfigMap per stack in _ml_remediation_stacks, on the stack's cluster
# and namespace, carrying its output.ml_remediation entry as policy.json
# (the control plane reads it from the recorded bundle; R9 of
# docs/proposals/ml-remediation.md). Labelled as an Install's objects are
# (the component owner and component) plus forge's managed set.
_ml_remediation_config_maps = lambda stacks: [any], owner: str, part_of: str -> [any] {
    [{
        apiVersion = "v1"
        kind = "ConfigMap"
        metadata = {
            name = ML_REMEDIATION_CONFIG_MAP
            namespace = s.cluster.namespace
            labels = {
                "app.kubernetes.io/name" = ML_REMEDIATION_CONFIG_MAP
                "app.kubernetes.io/managed-by" = "forge"
                "app.kubernetes.io/part-of" = part_of
                "forge.dev/component-owner" = owner
                "forge.dev/component" = ML_REMEDIATION_COMPONENT
                "forge.dev/cluster" = s.cluster.cluster
            }
        }
        data = {"policy.json" = _ml_compact_json(_ml_remediation_render([s])[0])}
    } for s in _ml_remediation_stacks(stacks)]
}

# A policy document as compact JSON (no whitespace), keys in the document's
# order: json.encode separates with ", " and ": ". The document is two
# levels deep (rules[] holds objects), so the encoding is spelled out.
_ml_compact_list = lambda xs: [any] -> str {
    "[" + ",".join([json.encode(x) for x in xs]) + "]"
}
_ml_compact_obj = lambda o: any -> str {
    "{" + ",".join([json.encode(k) + ":" + (_ml_compact_list(v) if typeof(v) == "list" else json.encode(v)) for k, v in o]) + "}"
}
_ml_compact_json = lambda doc: any -> str {
    "{" + ",".join([json.encode(k) + ":" + ( \
        ("[" + ",".join([_ml_compact_obj(r) for r in v]) + "]") if k == "rules" else \
        (_ml_compact_list(v) if typeof(v) == "list" else json.encode(v))) for k, v in doc]) + "}"
}

# A rule's approve: as declared, else True for a rule that rewinds.
_ml_rule_approve = lambda r: any -> bool {
    r.approve if r.approve != None else ("rewind" in r.do)
}

# output.ml_remediation (see Remediation): one policy document per stack
# that declares remediation.
_ml_remediation_render = lambda stacks: [any] -> [any] {
    [{
        "schema": "forge.dev/ml-remediation/v1"
        "cluster": s.cluster.cluster
        "mode": s.remediation.mode
        "namespaces": s.remediation.namespaces
        "queues": s.remediation.queues
        "gpu_conditions": s.remediation.gpu_conditions
        # skip_data only when set, so a policy without a rewind keeps its
        # digest (pkg/mlremediate.Rule omits it when false).
        "rules": [{"on": r.on, "do": r.do, "after": r.after, "approve": _ml_rule_approve(r)} | ({"skip_data": True} if r.skip_data else {}) for r in s.remediation.rules]
        "max_actions_per_hour": s.remediation.max_actions_per_hour
        "max_cordoned": s.remediation.max_cordoned
        "signal_max_age": s.remediation.signal_max_age
        "notify": s.remediation.notify
    } for s in stacks if s.remediation]
}

schema Spares:
    """Hot spare nodes the stack's runs restart onto (decision 29 of
    docs/proposals/reliant-for-ml.md; docs/proposals/ml-remediation.md §5).
    Set on `MLStack.spares`. Exactly one of `queue` or `standby_selector`.

    A Kueue spare (`queue`) holds `nodes` whole nodes with low-priority
    placeholder pods admitted through the queue's LocalQueue:

        spares = [forge.Spares {queue = "h100-research", nodes = 2, gpus_per_node = 8}]

    It needs the stack's `queue` slot to be Kueue (adopted or installed)
    with Kueue's `pod` and `deployment` integrations on: the chart's
    default, but not forge's TestedCharts values, which name only the
    training frameworks; an Install that lists frameworks without both is
    refused (an Adopt's config is not visible to the render), and a
    LocalQueue named `queue` in `queue_namespace` (default: the stack's
    ClusterTarget namespace), which the team declares. forge renders, on
    the stack's cluster:

      * the WorkloadPriorityClass and pod PriorityClass `forge-ml-spare`
        (kueue.x-k8s.io/v1beta2, the only version Kueue 0.21.0 serves;
        value ML_SPARE_PRIORITY, the pod class preemptionPolicy Never), so
        Kueue admits a placeholder only in quota and kube-scheduler preempts
        it for any run's pod. `priority_class` names your own pod class
        instead (forge then renders no PriorityClass);
      * the Deployment `forge-ml-spare-<queue>` of `nodes` replicas, labelled
        `kueue.x-k8s.io/queue-name: <queue>` (Kueue's deployment integration
        admits each pod as its own workload). Each pod is labelled
        `forge.dev/spare: "true"`, has required anti-affinity on
        kubernetes.io/hostname (one per node), the node_selector of the
        stack's Accelerators, and a pause container requesting a whole
        node's accelerators: `gpus_per_node` × the Accelerators `resource`
        (the KCL cannot read a node's capacity, so it is declared). The
        stack declares exactly one Accelerators for a Kueue spare;
      * with `prepull`, `image` (the run image, by digest) mounted as an
        image volume, which pulls it onto the node without running it
        (Kubernetes 1.35+ with containerd 2.1+). `image_volume = False`
        pulls it with an init container running `true` instead, for an
        older cluster (the image then needs a `true` on its PATH that
        works as non-root UID 65535 with all capabilities dropped).

    When a run's pod is deleted on a bad node, its replacement preempts a
    placeholder and binds in seconds; the Deployment re-creates the
    placeholder, which stays Pending until capacity returns.

    A standby spare (`standby_selector`) renders nothing onto a node and
    manages no taint: the team keeps the selected nodes tainted
    `forge.dev/spare=standby:NoSchedule` (its node pool config), and the
    remediation executor removes the taint from one on `replace`.

    Both render one `output.ml_spares` entry, every key always present,
    keys only ever added:

        {"cluster", "kind": "kueue" | "standby", "queue", "namespace",
         "selector", "nodes", "prepull", "image"}
    """
    queue?: str
    standby_selector?: {str:str}
    nodes: int
    prepull: bool = False
    # The run image to pre-pull, by digest.
    image?: str
    # The pull path: an image volume (the default) or an init container
    # running `true`.
    image_volume: bool = True
    # A whole node's accelerators: what each placeholder requests.
    gpus_per_node?: int
    # The namespace of the queue's LocalQueue, where the placeholders run.
    queue_namespace?: str
    # The pod PriorityClass name; the default is forge's own.
    priority_class?: str

    check:
        (1 if queue else 0) + (1 if standby_selector else 0) == 1, \
            "Spares declares both or neither of queue and standby_selector: exactly one. queue for Kueue placeholders, standby_selector for tainted standby nodes"
        nodes >= 1, \
            "Spares nodes ${nodes} must be 1 or more"
        not queue or regex.match(queue, _ML_KIND_RE), \
            "Spares queue '${queue}' must be a LocalQueue name (an RFC-1123 label)"
        not standby_selector or all k, v in standby_selector { k and v }, \
            "Spares standby_selector keys and values must be non-empty"
        not prepull or image, \
            "Spares prepull needs image: the run image to pre-pull, by digest (\"repo/train@sha256:...\")"
        not image or "@sha256:" in image, \
            "Spares image '${image}' must name a digest (\"repo/train@sha256:...\")"
        not queue or gpus_per_node, \
            "Spares queue '${queue}' needs gpus_per_node: each placeholder requests a whole node's accelerators"
        not gpus_per_node or gpus_per_node >= 1, \
            "Spares gpus_per_node ${gpus_per_node} must be 1 or more"
        not standby_selector or not prepull, \
            "Spares standby_selector cannot prepull: forge renders nothing onto a standby node. Pre-pull with the node pool's image config"
        not queue_namespace or regex.match(queue_namespace, _ML_KIND_RE), \
            "Spares queue_namespace '${queue_namespace}' must be a namespace name (an RFC-1123 label)"

# The priority of a spare placeholder: lowest, under every run's.
ML_SPARE_PRIORITY: int = -1000000
# The WorkloadPriorityClass and default PriorityClass name of spares.
ML_SPARE_PRIORITY_CLASS: str = "forge-ml-spare"
ML_SPARE_COMPONENT: str = "ml-spare"
# The label every placeholder pod carries; accel-idle skips it.
ML_SPARE_LABEL: str = "forge.dev/spare"
# The taint a standby spare carries; the executor removes it on replace.
ML_SPARE_STANDBY_TAINT: str = "forge.dev/spare=standby:NoSchedule"
_ML_SPARE_PAUSE_IMAGE: str = "registry.k8s.io/pause:3.10"

_ml_spare_ns = lambda s: any, sp: any -> str {
    sp.queue_namespace or s.cluster.namespace
}

# The Kueue integrations a forge.Install of Kueue sets in its structured
# values (managerConfig.structuredOverrides.integrations.frameworks), or
# None when it sets none (the chart's default enables pod and deployment).
_ml_kueue_frameworks = lambda q: any -> any {
    _v = q.chart.values if typeof(q) == "Install" and q.chart else {}
    _m = _v.managerConfig if "managerConfig" in _v and typeof(_v.managerConfig) == "dict" else {}
    _o = _m.structuredOverrides if "structuredOverrides" in _m and typeof(_m.structuredOverrides) == "dict" else {}
    _i = _o.integrations if "integrations" in _o and typeof(_o.integrations) == "dict" else {}
    _i.frameworks if "frameworks" in _i else None
}

# The stacks with at least one Kueue spare.
_ml_spare_stacks = lambda stacks: [any] -> [any] {
    [s for s in stacks if len([sp for sp in s.spares if sp.queue]) > 0]
}

_ml_spare_labels = lambda s: any, owner: str, part_of: str -> {str:str} {
    {
        "app.kubernetes.io/managed-by" = "forge"
        "app.kubernetes.io/part-of" = part_of
        "forge.dev/component-owner" = owner
        "forge.dev/component" = ML_SPARE_COMPONENT
        "forge.dev/cluster" = s.cluster.cluster
    }
}

# The Kueue spares' objects on each stack's cluster (see Spares): one
# WorkloadPriorityClass and pod PriorityClass per cluster, and a
# Deployment per spare.
_ml_spare_manifests = lambda stacks: [any], owner: str, part_of: str -> [any] {
    [{
        apiVersion = "kueue.x-k8s.io/v1beta2"
        kind = "WorkloadPriorityClass"
        metadata = {name = ML_SPARE_PRIORITY_CLASS, labels = _ml_spare_labels(s, owner, part_of)}
        value = ML_SPARE_PRIORITY
        description = "forge hot spare placeholders: admitted only in quota no run needs"
    } for s in _ml_spare_stacks(stacks)] \
    + [{
        apiVersion = "scheduling.k8s.io/v1"
        kind = "PriorityClass"
        metadata = {name = ML_SPARE_PRIORITY_CLASS, labels = _ml_spare_labels(s, owner, part_of)}
        value = ML_SPARE_PRIORITY
        preemptionPolicy = "Never"
        globalDefault = False
        description = "forge hot spare placeholders: preempted by any run's pod"
    } for s in _ml_spare_stacks(stacks) if any sp in s.spares { sp.queue and not sp.priority_class }] \
    + [_ml_spare_deployment(s, sp, _ml_spare_labels(s, owner, part_of)) for s in stacks for sp in s.spares if sp.queue]
}

_ml_spare_deployment = lambda s: any, sp: any, labels: {str:str} -> any {
    _name = "forge-ml-spare-${sp.queue}"
    _acc = s.accelerators[0]
    _pod = {"app.kubernetes.io/name" = _name, "forge.dev/spare" = "true"}
    _kueue = {"kueue.x-k8s.io/queue-name" = sp.queue, "kueue.x-k8s.io/priority-class" = ML_SPARE_PRIORITY_CLASS}
    _vol = sp.prepull and sp.image_volume
    _init = sp.prepull and not sp.image_volume
    _req = {"${_acc.resource}" = str(sp.gpus_per_node)}
    {
        apiVersion = "apps/v1"
        kind = "Deployment"
        metadata = {
            name = _name
            namespace = _ml_spare_ns(s, sp)
            labels = labels | _pod | _kueue
        }
        spec = {
            replicas = sp.nodes
            # Release held GPUs and anti-affinity slots before replacing spares.
            strategy = {type = "Recreate"}
            selector = {matchLabels = _pod}
            template = {
                metadata = {labels = _pod | _kueue}
                spec = {
                    priorityClassName = sp.priority_class or ML_SPARE_PRIORITY_CLASS
                    terminationGracePeriodSeconds = 0
                    automountServiceAccountToken = False
                    if _acc.node_selector:
                        nodeSelector = _acc.node_selector
                    affinity = {podAntiAffinity = {requiredDuringSchedulingIgnoredDuringExecution = [{
                        labelSelector = {matchLabels = _pod}
                        topologyKey = "kubernetes.io/hostname"
                    }]}}
                    if _init:
                        initContainers = [{
                            name = "prepull"
                            image = sp.image
                            imagePullPolicy = "IfNotPresent"
                            command = ["true"]
                            securityContext = {
                                runAsNonRoot = True
                                runAsUser = 65535
                                allowPrivilegeEscalation = False
                                capabilities = {drop = ["ALL"]}
                                seccompProfile = {type = "RuntimeDefault"}
                            }
                        }]
                    containers = [{
                        name = "pause"
                        image = _ML_SPARE_PAUSE_IMAGE
                        resources = {requests = _req, limits = _req}
                        securityContext = {
                            runAsNonRoot = True
                            runAsUser = 65535
                            allowPrivilegeEscalation = False
                            capabilities = {drop = ["ALL"]}
                            seccompProfile = {type = "RuntimeDefault"}
                        }
                        if _vol:
                            volumeMounts = [{name = "prepull", mountPath = "/prepull", readOnly = True}]
                    }]
                    if _vol:
                        volumes = [{name = "prepull", image = {reference = sp.image, pullPolicy = "IfNotPresent"}}]
                }
            }
        }
    }
}

# output.ml_spares (see Spares): one entry per declared spare.
_ml_spares_render = lambda stacks: [any] -> [any] {
    [{
        "cluster": s.cluster.cluster
        "kind": "kueue" if sp.queue else "standby"
        "queue": sp.queue or ""
        "namespace": _ml_spare_ns(s, sp) if sp.queue else ""
        "selector": sp.standby_selector or {}
        "nodes": sp.nodes
        "prepull": sp.prepull
        "image": sp.image or ""
    } for s in stacks for sp in s.spares]
}

schema MLStack:
    """The ML components one cluster declares, each adopted or installed.
    Set on `Bundle.ml_stacks`, one per cluster.

    A stack declares any subset of components: only `cluster` is required
    and every slot is optional, so a stack of one component is valid and
    renders only that component. Adopt the DCGM exporter alone, or install
    Kueue alone, and nothing else is rendered for a slot left unset; add
    the next component when the cluster needs it. The example below fills
    every slot to show each one:

        ml_stacks = [forge.MLStack {
            cluster = forge.ClusterTarget {cluster = "gke_acme_us-central1_gpu", namespace = "forge-ml"}
            # Component kinds the last `forge ml discover` found running that forge did not install.
            observed = ["gpu-operator", "dcgm-exporter", "kueue"]
            observed_at = "2026-11-25"
            accelerators = [forge.Accelerators {
                vendor = "nvidia"
                metrics = forge.Adopt {kind = "dcgm-exporter", namespace = "gpu-operator", version = "3.3.9"}
            }]
            node_health = forge.Install {
                kind = "node-problem-detector"
                chart = forge.HelmChart {name = "node-problem-detector", repo = "https://charts.deliveryhero.io/",
                                         chart = "node-problem-detector", version = "2.3.14", namespace = "forge-ml", delivery = "bundle"}
            }
            queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
            training = [forge.Adopt {kind = "jobset"}]
            serving = [forge.Adopt {kind = "kserve"}]
            monitoring = [forge.Adopt {kind = "kube-state-metrics", namespace = "monitoring"}]
            decisions = [forge.RecommendationDecision {
                id = "kubelet-tracing-off", decision = "dismiss"
                reason = "GKE does not expose kubelet tracing config", expires = "2027-06-01"
            }]
        }]

    Scraping a component is not a field of the stack: the DCGM exporter
    above is scraped by an `Observability.telemetry` entry beside it (the
    module header shows one). forge's node agent collects it on a cluster
    a forge workload runs on, or on this stack's cluster when a
    forge.NodeAgent targets it (`Observability.node_agents`).

    The refusals, each naming the kind and the fix: a kind both adopted and
    installed; a kind installed twice; an Install of a kind in `observed`
    (adopt the running one instead); two Accelerators of one vendor; a
    decision id twice; an Install chart bound to another cluster.

    What renders (`forge env render <env> --json`):

      * each Install: a `bundled_charts` entry (delivery "bundle") or a
        `helm_charts` entry (delivery "bootstrap") on the stack's cluster,
        with the `labels` forge stamps on every object the chart renders;
      * each bundle Install's namespace: a Namespace in `manifests`, unless
        the env already renders or declares it;
      * the stack's cluster: forge's node agent (and its destination
        credential, delivered through this stack's ClusterTarget, so its
        connected_cluster), when observability is on with a destination,
        forge owns collection (no telemetry_collector) and a component is
        scraped through the deprecated fields below. A forge.NodeAgent
        (`Observability.node_agents`) is the declared way to run the agent
        on the stack's cluster; it is not a field of the stack;
      * deprecated (v1.14.0), still rendered: each component scraped through
        its own fields (an Adopt or an Install with selector and port): a
        `telemetry` target (attachment "observability", source
        `ml-stack:<cluster>`) when observability is on, unless the env
        declares a Telemetry of the same service_name, which replaces it;
      * `output.ml_stacks`, the declared stack for tools to read without
        parsing KCL (forge ml discover, the control plane), one entry per
        stack:

            {
              "cluster": "<kube context>", "namespace": "<ClusterTarget.namespace>",
              "observed": ["<kind>", ...], "observed_at": "<YYYY-MM-DD or empty>",
              "accelerators": [{"vendor", "resource", "node_selector"}],
              "components": [{
                "slot": "accelerators" | "node_health" | "queue" | "training" |
                        "serving" | "monitoring" | "pull_cache",
                "vendor": "<the Accelerators vendor, slot accelerators only, else empty>",
                "mode": "adopt" | "install", "kind", "namespace",
                "version": "<Adopt.version, or the Install chart's version>",
                "selector", "port" (0 when unset), "allow" (the deprecated
                  scrape fields, either mode),
                "note",
                "service_name": "<the deprecated derived scrape's service.name when it renders, else empty>",
                "chart": "<the Install chart's name, else empty>", "reason",
                "service_name_declared": true (only when the component
                  declares the deprecated service_name; absent otherwise)
              }],
              "decisions": [{"id", "decision", "reason", "expires"}]
            }

        Every key is always present (empty when unset), but for
        service_name_declared; keys are only ever added.
      * each `remediation` not mode "off": the ConfigMap
        `forge-ml-remediation` in `manifests` (see Remediation);
      * `output.ml_remediation`, one forge.dev/ml-remediation/v1 policy
        document per stack that declares `remediation` (see Remediation);
        absent when none does;
      * each Kueue `spares` entry: its placeholder Deployment and the
        `forge-ml-spare` priority classes in `manifests`, and every entry
        in `output.ml_spares` (see Spares); absent when none is declared.
    """
    # Where the stack lives. `cluster` is the kube context.
    cluster: ClusterTarget
    accelerators: [Accelerators] = []
    node_health?: MLComponent
    queue?: MLComponent
    training: [MLComponent] = []
    serving: [MLComponent] = []
    monitoring: [MLComponent] = []
    # An image pull cache (Spegel, a registry mirror).
    pull_cache?: MLComponent
    # Component kinds the last `forge ml discover` found running that forge
    # did not install. An Install of one is refused.
    observed: [str] = []
    # When that discovery ran, YYYY-MM-DD.
    observed_at?: str
    decisions: [RecommendationDecision] = []
    # Opt-in node remediation for the cluster's runs (forge.Remediation):
    # recommend-only in this release, rendered as output.ml_remediation.
    remediation?: Remediation
    # Hot spares the runs restart onto (forge.Spares), rendered as Kueue
    # placeholders or recorded as standby nodes, and as output.ml_spares.
    spares: [Spares] = []

    check:
        all sp in spares { not sp.queue or (queue and queue.kind == "kueue") }, \
            "MLStack '${cluster.cluster}' declares Spares queue ${[sp.queue for sp in spares if sp.queue]} but its queue slot is not Kueue: a Kueue spare needs queue = forge.Adopt {kind = \"kueue\"} or forge.Install {kind = \"kueue\"}. Without Kueue, declare forge.Spares {standby_selector = {...}} on nodes tainted forge.dev/spare=standby:NoSchedule"
        not any sp in spares { sp.queue } or _ml_kueue_frameworks(queue) == None or ("pod" in _ml_kueue_frameworks(queue) and "deployment" in _ml_kueue_frameworks(queue)), \
            "MLStack '${cluster.cluster}' declares a Kueue spare but its Kueue Install sets integrations.frameworks without \"pod\" and \"deployment\": Kueue then ignores the placeholder Deployment and it holds a node outside quota. Add both to frameworks"
        all sp in spares { not sp.queue or len(accelerators) == 1 }, \
            "MLStack '${cluster.cluster}' declares a Kueue spare with ${len(accelerators)} Accelerators: declare exactly one forge.Accelerators, whose resource each placeholder requests"
        len(_duplicates([sp.queue for sp in spares if sp.queue])) == 0, \
            "MLStack '${cluster.cluster}' declares spares for queue ${_duplicates([sp.queue for sp in spares if sp.queue])} twice: one forge.Spares per queue. Raise its nodes"
        all k in observed { regex.match(k, _ML_KIND_RE) }, \
            "MLStack '${cluster.cluster}'.observed names ${[k for k in observed if not regex.match(k, _ML_KIND_RE)]}, which are not component kinds (RFC-1123 labels)"
        not observed_at or regex.match(observed_at, _DELIVERY_DATE_RE), \
            "MLStack '${cluster.cluster}'.observed_at '${observed_at}' must be a YYYY-MM-DD date"
        len(_ml_both(_ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache))) == 0, \
            "MLStack '${cluster.cluster}' both adopts and installs ${_ml_both(_ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache))}: a component is adopted (read where it runs) or installed (forge's own), never both. Keep the forge.Adopt if the cluster already runs it; otherwise drop the Adopt"
        len(_duplicates([e.c.kind for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == "Install"])) == 0, \
            "MLStack '${cluster.cluster}' installs ${_duplicates([e.c.kind for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == 'Install'])} twice: one install of a component per cluster. Remove the duplicate forge.Install"
        len([e.c.kind for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == "Install" and e.c.kind in observed]) == 0, \
            "MLStack '${cluster.cluster}': discovery found ${[e.c.kind for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == 'Install' and e.c.kind in observed]} running (observed); adopt it with forge.Adopt instead of installing a second one — two DCGM exporters on one node break each other's profiling counters. If it is gone, re-run forge ml discover so observed says so"
        len(_duplicates([a.vendor for a in accelerators])) == 0, \
            "MLStack '${cluster.cluster}' declares accelerators of vendor ${_duplicates([a.vendor for a in accelerators])} twice: one forge.Accelerators per vendor. Merge them"
        len(_duplicates([d.id for d in decisions])) == 0, \
            "MLStack '${cluster.cluster}' decides recommendation ${_duplicates([d.id for d in decisions])} twice: one forge.RecommendationDecision per rule id. Keep one"
        len([e.c.chart.name for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == "Install" and e.c.chart.cluster and _eso_context(e.c.chart) != cluster.cluster]) == 0, \
            "MLStack '${cluster.cluster}' installs chart ${[e.c.chart.name for e in _ml_slot_entries(accelerators, node_health, queue, training, serving, monitoring, pull_cache) if typeof(e.c) == 'Install' and e.c.chart.cluster and _eso_context(e.c.chart) != cluster.cluster]} on another cluster: an Install lands on its stack's cluster. Drop the chart's cluster (it defaults to the stack's), or move the Install to that cluster's stack"

# ---------------------------------------------------------------------------
# Lowering helpers (wired in kcl/render.k and the Bundle check).
# ---------------------------------------------------------------------------

# Every component of a stack, in slot order: {slot, vendor, c}. Fields, not
# the MLStack, so the MLStack check can call it.
_ml_slot_entries = lambda accelerators: [any], node_health: any, queue: any, training: [any], serving: [any], monitoring: [any], pull_cache: any -> [any] {
    [{"slot": "accelerators", "vendor": a.vendor, "c": a.metrics} for a in accelerators if a.metrics] \
        + ([{"slot": "node_health", "vendor": "", "c": node_health}] if node_health else []) \
        + ([{"slot": "queue", "vendor": "", "c": queue}] if queue else []) \
        + [{"slot": "training", "vendor": "", "c": c} for c in training] \
        + [{"slot": "serving", "vendor": "", "c": c} for c in serving] \
        + [{"slot": "monitoring", "vendor": "", "c": c} for c in monitoring] \
        + ([{"slot": "pull_cache", "vendor": "", "c": pull_cache}] if pull_cache else [])
}

_ml_entries = lambda s: MLStack -> [any] {
    _ml_slot_entries(s.accelerators, s.node_health, s.queue, s.training, s.serving, s.monitoring, s.pull_cache)
}

# The kinds a stack both adopts and installs, sorted.
_ml_both = lambda entries: [any] -> [str] {
    _adopted = [e.c.kind for e in entries if typeof(e.c) == "Adopt"]
    sorted({e.c.kind: 0 for e in entries if typeof(e.c) == "Install" and e.c.kind in _adopted})
}

# A kube context as a service.name suffix (the CloudNativePG operator
# target's spelling).
_ml_ctx_suffix = lambda ctx: str -> str {
    regex.replace(ctx.lower(), r"[^-a-z0-9_.]", "-").strip("-_.")
}

# The service.name of a component's scrape, or "" when it declares no port:
# its own service_name, else ml-<kind>, suffixed with the cluster when the env
# has several stacks. Adopt and Install scrape alike.
_ml_scrape_svc = lambda c: any, ctx: str, nstacks: int -> str {
    (c.service_name or (ML_SERVICE_PREFIX + c.kind + ("-" + _ml_ctx_suffix(ctx) if nstacks > 1 else ""))) if c.port else ""
}

# The namespace a component's scrape discovers pods in: the adoption's, or
# the installed chart's ("" for any namespace).
_ml_scrape_ns = lambda c: any -> str {
    (c.namespace or "") if typeof(c) == "Adopt" else c.chart.namespace
}

# Every scraped component of the env's stacks: {svc, cluster, c}.
_ml_scrapes = lambda stacks: [any] -> [any] {
    [{
        "svc": _ml_scrape_svc(e.c, s.cluster.cluster, len(stacks))
        "cluster": s.cluster.cluster
        "c": e.c
    } for s in stacks for e in _ml_entries(s) if _ml_scrape_svc(e.c, s.cluster.cluster, len(stacks))]
}

# The Telemetry each scraped component lowers to, when the env's
# observability is on (else none). `taken` are the service names the env's
# own Telemetry declares: one of those replaces the derived scrape.
_ml_telemetry = lambda stacks: [any], obs_on: bool, taken: [str] -> [Telemetry] {
    [Telemetry {
        service_name = x.svc
        scope = "platform"
        cluster = x.cluster
        namespaces = [_ml_scrape_ns(x.c)] if _ml_scrape_ns(x.c) else []
        selector = x.c.selector
        metrics = [MetricsScrape {
            port = x.c.port
            allow = "|".join(x.c.allow) if x.c.allow else Undefined
        }]
    } for x in _ml_scrapes(stacks) if x.svc not in taken] if obs_on else []
}

# The HelmChart each Install lowers to, on its stack's cluster: {kind, chart}.
_ml_install_charts = lambda stacks: [any] -> [any] {
    [{
        "kind": e.c.kind
        "chart": e.c.chart if e.c.chart.cluster else e.c.chart | {cluster = s.cluster}
    } for s in stacks for e in _ml_entries(s) if typeof(e.c) == "Install"]
}

# The Namespaces the env's bundle Installs and remediation policy
# ConfigMaps need, one per (cluster, namespace): forge creates none for a bundle chart. `rendered` are the
# "<cluster>/<namespace>" pairs the env already renders or declares, and
# Kubernetes' own namespaces are never rendered. Labelled with the component
# owner and never pruned: a namespace may hold more than the chart, and
# deleting it deletes everything in it.
_ml_namespaces = lambda stacks: [any], owner: str, rendered: [str] -> [any] {
    _want = {"${_eso_context(x.chart)}/${x.chart.namespace}": [_eso_context(x.chart), x.chart.namespace] \
        for x in _ml_install_charts(stacks) if x.chart.delivery == "bundle"} \
        | {"${s.cluster.cluster}/${s.cluster.namespace}": [s.cluster.cluster, s.cluster.namespace] for s in _ml_remediation_stacks(stacks)} \
        | {"${s.cluster.cluster}/${_ml_remediation_executor(s).namespace}": [s.cluster.cluster, _ml_remediation_executor(s).namespace] for s in _ml_remediation_executor_stacks(stacks)} \
        | {"${s.cluster.cluster}/${_ml_spare_ns(s, sp)}": [s.cluster.cluster, _ml_spare_ns(s, sp)] for s in stacks for sp in s.spares if sp.queue}
    [{
        apiVersion = "v1"
        kind = "Namespace"
        metadata = {
            name = p[1]
            labels = {
                "app.kubernetes.io/managed-by" = "forge"
                "forge.dev/component-owner" = owner
                "forge.dev/cluster" = p[0]
            }
            annotations = {"kustomize.toolkit.fluxcd.io/prune" = "disabled"}
        }
    } for k, p in _want if k not in rendered and p[1] not in _ML_SYSTEM_NAMESPACES]
}

# Namespaces Kubernetes owns: never rendered for an Install.
_ML_SYSTEM_NAMESPACES: [str] = ["default", "kube-system", "kube-public", "kube-node-lease"]

# The kube contexts the env's Installs and remediation policy ConfigMaps
# apply to: targeted contexts.
_ml_install_contexts = lambda stacks: [any] -> [str] {
    [s.cluster.cluster for s in stacks if len([e for e in _ml_entries(s) if typeof(e.c) == "Install"]) > 0] \
        + [s.cluster.cluster for s in _ml_remediation_stacks(stacks)] \
        + [s.cluster.cluster for s in _ml_spare_stacks(stacks)]
}

# One component, as output.ml_stacks[].components[] (see MLStack). svc is
# its scrape's service.name when the scrape renders, else "".
_ml_render_component = lambda e: any, svc: str -> any {
    _c = e.c
    _adopt = typeof(_c) == "Adopt"
    {
        "slot": e.slot
        "vendor": e.vendor
        "mode": "adopt" if _adopt else "install"
        "kind": _c.kind
        "namespace": (_c.namespace or "") if _adopt else _c.chart.namespace
        "version": (_c.version or "") if _adopt else _c.chart.version
        "selector": _c.selector or {}
        "port": _c.port or 0
        "allow": _c.allow
        "note": (_c.note or "") if _adopt else ""
        "service_name": svc
        "chart": "" if _adopt else _c.chart.name
        "reason": "" if _adopt else (_c.reason or "")
        # Only when the component declares the deprecated service_name, so a
        # project that does not renders exactly the v1.13.0 document.
        if _c.service_name:
            "service_name_declared": True
    }
}

# output.ml_stacks (see MLStack). A scrape renders when the env's
# observability is on: as the derived Telemetry, or as the env's own
# Telemetry of that service name, which replaces it.
_ml_render = lambda stacks: [any], obs_on: bool -> [any] {
    [{
        "cluster": s.cluster.cluster
        "namespace": s.cluster.namespace
        "observed": s.observed
        "observed_at": s.observed_at or ""
        "accelerators": [{"vendor": a.vendor, "resource": a.resource, "node_selector": a.node_selector or {}} for a in s.accelerators]
        "components": [_ml_render_component(e, _ml_scrape_svc(e.c, s.cluster.cluster, len(stacks)) if obs_on else "") for e in _ml_entries(s)]
        "decisions": [{"id": d.id, "decision": d.decision, "reason": d.reason, "expires": d.expires} for d in s.decisions]
    } for s in stacks]
}

# A digest-pinned OCI reference with no tag: `repository@sha256:<64 hex>`.
# A tag, even one that looks like a digest, is mutable and refused.
_ML_PINNED_REF_RE: str = r"^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[a-f0-9]{64}$"

# The prefix of a release_inputs VALUE that names a declared model.
ML_MODEL_INPUT_PREFIX: str = "model:"

schema Model:
    """A model the env serves, recorded in every release as an `oci`
    artifact by digest (docs/proposals/ml-mvp.md §2.1–2.3): on `Bundle.models`.

        models = [forge.Model {
            name = "support-assistant"
            ref = "registry.example/acme/models/support-assistant@sha256:…"        # the ModelPack
            modelcar = "registry.example/acme/modelcars/support-assistant@sha256:…" # its runnable image
            contract = "openai-chat"
        }]

    `ref` is the ModelPack `forge ml model push` printed: the model's
    identity. `modelcar` is the image KServe's modelcar runs (the
    InferenceService's storageUri), built from the same files. Both are
    digest-pinned with no tag; a tag is refused, never resolved.

    A `forge.Manifests` group names the model as a release input with the
    value `model:<name>`, which resolves to the model's `modelcar`:

        release_inputs = {"input:support-assistant": "model:support-assistant"}

    Every release cut records the ModelPack digest and the modelcar digest
    in the release ledger (artifacts `<repo>#model:<name>` and
    `<repo>#modelcar:<name>`, oci, mode variant); the cut verifies both are
    in their registries and that the modelcar holds exactly the ModelPack's
    files under /models, refusing a modelcar of other weights. Promotion moves them by digest with the release.
    `contract` names the model's input/output contract (`openai-chat`,
    `openai-completions`, or a file in the repo); forge records nothing
    from it yet.
    """
    name: str
    ref: str
    modelcar?: str
    contract?: str

    check:
        regex.match(name, _ML_KIND_RE) and len(name) <= 63, "Model.name '${name}' must be an RFC-1123 label"
        regex.match(ref, _ML_PINNED_REF_RE), \
            "Model '${name}': ref '${ref}' must be a digest-pinned OCI reference with no tag (repository@sha256:<64 hex>): a tag is mutable, so a release never records one"
        not modelcar or regex.match(modelcar, _ML_PINNED_REF_RE), \
            "Model '${name}': modelcar '${modelcar}' must be a digest-pinned image reference with no tag (repository@sha256:<64 hex>): a tag is mutable, so a release never records one"
        not contract or len(contract) <= 256, "Model '${name}': contract is at most 256 characters"

# A release_inputs value with any `model:<name>` of a declared model replaced
# by that model's modelcar reference; every other value is kept as written.
# A named model with no modelcar keeps the value (Bundle's check refuses it).
_ml_model_input = lambda models: [any], v: str -> str {
    _name = v[len(ML_MODEL_INPUT_PREFIX):] if v.startswith(ML_MODEL_INPUT_PREFIX) else ""
    _hits = [m.modelcar for m in models if _name and m.name == _name and m.modelcar]
    _hits[0] if _hits else v
}

# The release_inputs values naming a declared model that has no modelcar.
_ml_inputs_without_modelcar = lambda models: [any], groups: [any] -> [str] {
    [v for g in groups for _, v in g.release_inputs if v.startswith(ML_MODEL_INPUT_PREFIX) and any m in models {m.name == v[len(ML_MODEL_INPUT_PREFIX):] and not m.modelcar}]
}

# output.models (see Model).
_ml_models_render = lambda models: [any] -> [any] {
    [{
        "name": m.name
        "ref": m.ref
        if m.modelcar:
            "modelcar": m.modelcar
        if m.contract:
            "contract": m.contract
    } for m in models]
}

# A forge.Manifests group with every `model:<name>` release input resolved
# to that model's modelcar reference: the ONE view every reader of a group's
# release_inputs uses (the release consumer entity and the raw-manifest
# path). With no models the group is returned as is, so renders are unchanged.
_manifest_group_resolved = lambda g: any, models: [any] -> any {
    g | {release_inputs = {k: _ml_model_input(models, v) for k, v in g.release_inputs}} if models else g
}
