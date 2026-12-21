---
name: observability/destination
description: Where an environment's telemetry goes — the typed `forge.Observability` declaration on a Bundle (destination endpoint + headers secret, signals, sampling, retention), what forge renders for it on host/compose, on a cluster (the node-agent DaemonSet) and on forge.OnHosted, and how to send telemetry to your own OTLP backend.
keywords:
  - datadog
  - export telemetry
  - honeycomb
  - new relic
  - send telemetry elsewhere
---

# Observability destination

An environment declares **where its telemetry goes**; forge renders the plumbing. Apps export OTLP to a local endpoint and never learn the backend.

```
app ──OTLP──▶ local endpoint (forge-generated) ──▶ destination (declared per env)
              compose collector │ node agent        local ClickStack │ any OTLP URL │ the platform's
```

It is one typed field on the Bundle, not a mode:

```python
observability = forge.Observability {
    destination = forge.ObservabilityDestination {
        endpoint = "https://otlp.example.com"        # absolute http(s) URL
        protocol = "http/protobuf"                   # or "grpc"
        headers_secret = forge.ObservabilitySecretRef {name = "otlp-auth", key = "headers"}
    }
}
```

More backends: `.../exports`. `headers_secret` is read at agent start. For a renewed credential, declare `token_secret = forge.ObservabilitySecretRef {name = "otlp-token", key = "token"}` instead (the key holds just the token).

## The fields

| Field | Default | Meaning |
|---|---|---|
| `Bundle.observability` | unset | **Unset = telemetry off, cleanly.** No endpoint is injected anywhere and nothing is rendered. |
| `enabled` | `True` | `False` is the same as unset, spelled where it can be flipped |
| `destination.endpoint` | — | OTLP base URL (required inside a destination) |
| `destination.protocol` | `http/protobuf` | `grpc` also supported |
| `destination.headers_secret` | none | `{name, key}`: a reference, **never an inline value**. The value is a JSON object of header → value, e.g. `{"authorization": "<key>"}` |
| `destination.token_secret` | none | `{name, key}`: a **bare bearer token** that is renewed in place. The agent mounts the Secret as a file (whole-directory volume, optional, so it starts before the Secret exists) and `bearertokenauth{filename}` sends `Authorization: Bearer <token>`, re-reading it on change: **no restart on renewal**. Exclusive with `headers_secret`. Cluster only; the local forwarder refuses it |
| `destination.token_from_control_plane` | `False` | the destination is the **control plane's OTLP ingest**, authenticated with the per-environment token the control plane delivers and renews. forge declares a `forge.ControlPlaneSecret` (`forge-otlp-token`, key `token`, in `agent.namespace`) on every cluster running the node agent and points `token_secret` at it, so nothing else is written. Exclusive with `headers_secret` / `token_secret`; needs `control_plane` and a connected cluster per agent cluster. See `deploy/control-plane-secret` |
| `signals.traces / metrics / logs` | `True` | an off signal is `OTEL_<SIGNAL>_EXPORTER=none` at the app and has no collector pipeline |
| `signals.profiles` | unset | unset = **on with the local ClickStack** (no destination, `profiles_port` set), off everywhere else; `True` adds a profiles pipeline (and the `service.profilesSupport` gate), so the backend must store them. See `observability/profiles` |
| `sampling.traces_ratio` | `1.0` | **head sampling in the SDK**: every workload gets `OTEL_TRACES_SAMPLER=parentbased_traceidratio` + `OTEL_TRACES_SAMPLER_ARG=<ratio>`, so each service follows the root span and a trace is whole or absent. No collector samples traces. Needs a destination; your own sampler env wins |
| `sampling.errors_always` | `False` | keeping every ERROR trace is a *tail* decision (a head sampler cannot know a trace will fail), which needs the whole trace in one gateway. Forge renders none, so with `traces_ratio < 1` it is refused unless `destination_tail_samples = True` declares that the destination's gateway keeps error traces itself |
| `sampling.destination_tail_samples` | `False` | the destination's promise (e.g. the hosted platform's gateway), carried in the render; forge does not enforce it |
| `retention.{traces,metrics,logs}_days` | `0` | hints. The local ClickStack takes one table TTL (the longest); a node agent has no storage and ignores them |
| `local_port` | `0` | the loopback port the env's collector publishes; host processes export there. Not needed in a container-free env (see below) |
| `profiles_port` | `0` | the loopback port of the local profiles collector (`otel-profiles`, beside ClickStack only); host processes get `OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT` aimed there |
| `agent.namespace / image / memory_limit_mib` | `forge-observability`, contrib pinned by digest, 256 | the node agent |
| `agent.kubernetes_inventory` | unset | **opt-in**: `forge.KubernetesInventory {}` ships each agent cluster's Nodes, DaemonSets, Deployments and Events, and stamps `k8s.cluster.name` / `k8s.node.name` on the agent's scrapes. See [Kubernetes inventory](#kubernetes-inventory-opt-in) |


## What each runtime gets

| Runtime | Rendered | Workload env |
|---|---|---|
| **Host** (`forge env up`) | with no destination: the local ClickStack stores everything (today's default). With one: an `otel-forwarder` compose service replaces it and forwards there; its pipelines are rendered into `.forge/observability/forwarder.yaml` | `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:<local_port>` + `_PROTOCOL=http/protobuf`, **as a pair** |
| **Cluster** (`OnCluster`: k3d or any `ClusterTarget`) | with a destination: the **node agent** — DaemonSet, ServiceAccount, ClusterRole, ConfigMap and a node-local Service `otel-agent` (`internalTrafficPolicy: Local`) in `agent.namespace`, plus the NetworkPolicy telemetry allow. With no destination: nothing — loopback is unreachable from a cluster, so cluster workloads export nothing | `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-agent.<ns>.svc.cluster.local:4318` + `_PROTOCOL` |
| **Hosted** (`OnHosted`) | **nothing.** The platform runs its own agent and injects the endpoint | only `OTEL_EXPORTER_OTLP_PROTOCOL` and the `OTEL_<SIGNAL>_EXPORTER=none` switches; the endpoint is the operator's |

An author's own `OTEL_EXPORTER_OTLP_*` (endpoint or protocol, for any signal) wins **whole**: forge never pairs your endpoint with its protocol.

## The node agent

Apps **push** traces, metrics and profiles over OTLP. The agent pulls only what cannot push: container stdout (`filelog`) and kubelet/node metrics (`kubeletstats`). It scrapes no application endpoints. `k8sattributes` **enriches** (pod, namespace, node, workload labels); it decides nothing about whose data it is. Authentication is the destination's headers, read from the Secret into `FORGE_OTLP_HEADERS`. Attributing records to an owner is the receiving platform's rule, never forge's.

What `filelog` costs: a **read-only hostPath on `/var/log/pods`** (container logs are root-readable on the node), a hostPath for checkpoints and the exporter's persistent queue, root with every capability dropped and a read-only root filesystem. hostPath is forbidden by pod-security `baseline`, so the agent gets its **own namespace labelled `privileged`**. That is why it is never rendered by the Restricted (hosted) profile: its kinds (DaemonSet, ClusterRole) are outside `RestrictedKinds` on purpose.

### forge.NodeAgent: the agent on a cluster you name

The agent runs on every cluster a forge workload runs on, implicitly. `forge.NodeAgent` is the same agent as a building block, one per cluster, in `Observability.node_agents`:

```kcl
_gpu = forge.ClusterTarget {cluster = "gke_acme_us-central1_gpu", namespace = "forge-ml", connected_cluster = "gpu"}

observability = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    node_agents = [forge.NodeAgent {
        target = _gpu                                          # the cluster's own ClusterTarget, reused
        memory_limit_mib = 512                                 # optional: overrides agent.memory_limit_mib here
        kubernetes_inventory = forge.KubernetesInventory {}    # optional: replaces agent.kubernetes_inventory here
    }]
    telemetry = [forge.Telemetry {cluster = "gke_acme_us-central1_gpu", ...}]   # scrapes stay here
}
```

- **Placement** is a `forge.ClusterTarget`: `cluster` is the kube context; `connected_cluster` delivers the `token_from_control_plane` credential and binds the cluster for a control-plane deploy. The agent runs in `agent.namespace` (every workload dials it there), not the target's namespace.
- **One agent per cluster.** On a cluster with no forge workload (only a HelmChart, an operator, an ML stack) it places the agent; on one with a workload it configures the implicit agent, never a second. Two NodeAgents on one cluster are refused; one there that overrides nothing has no effect, and `forge env render` warns.
- **Overrides**: `image`, `memory_limit_mib`, `kubernetes_inventory` override `agent`'s on that cluster; `forge.KubernetesInventory {enabled = False}` turns the env-wide inventory off there.
- **Scrapes are not a NodeAgent field**: a `forge.Telemetry` naming the cluster is collected by whichever agent runs there.
- It renders with a destination. With `telemetry_collector` it still renders, as the implicit agent does (that collector takes the scrapes).
- The cluster becomes one the env deploys to: lifecycle, single-cluster Flux and credential-delivery checks apply to it.

A cluster telemetry target on a cluster no agent runs on is listed in `output.uncollected_telemetry`, and `forge env render` warns that it is not collected, naming the NodeAgent that would collect it.

### Kubernetes inventory (opt-in)

The node agent sees what each node sees. A cluster's own objects come from the API server, through one more collector that is off unless you declare it:

```kcl
observability = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    agent = forge.ObservabilityAgent {
        kubernetes_inventory = forge.KubernetesInventory {}   # node_interval = "60s", workload_interval = "300s", events = True
    }
}
```

On every cluster the agent runs on (a NodeAgent's own `kubernetes_inventory` replaces it on its cluster), that adds:

- **The cluster collector**: a one-replica Deployment `cluster-collector` (with its ConfigMap and ServiceAccount of the same name) in `agent.namespace`, exporting to the agent's destination with the agent's credential. Its `k8sobjects` receiver pulls `nodes` every `node_interval` and apps `daemonsets` and `deployments` every `workload_interval`, and watches events.k8s.io `events` (unless `events = False`; on GKE it can stall: `observability/destination/events-stall`). Each object is one log record: k8sobjects' `k8s.resource.name` attribute naming the kind, the resource attribute `k8s.cluster.name` (the cluster's kube context), and as the body the object projected onto an allowlist (an Event inside its watch envelope, `{type, object}`). It sets no `service.name`. A config change rolls the collector (its pod template carries the config's SHA-256).
- **Only inventory fields leave the cluster.** A whole Deployment carries credentials (env values, args, the last-applied annotation), so the collector wipes each body and copies back only: kind, apiVersion, its name, namespace, uid, creation and deletion times and generation; the labels `app.kubernetes.io/{name,instance,version,component,part-of,managed-by}`, `helm.sh/chart` and `forge.dev/component-owner`; a Node's pool and GPU labels (`inventory-objects`); container names and images (first 8); replica and scheduling counts; a Node's capacity, allocatable, `nodeInfo` versions, `unschedulable` and `providerID`; condition `type`/`status`/`reason`/transition time (first 16, never `message`); and an Event's type, reason, action, reporting controller, times, counts and `regarding`. Annotations, env, args, commands, other labels, messages and an Event's `note` never ship.
- **A read-only ClusterRole** `<agent.namespace>-cluster-collector`: get/list/watch on `nodes`, apps `daemonsets`/`deployments` and, with `events`, events.k8s.io `events`. Never Secrets, never `nodes/proxy`, no write verb.
- **The cluster and node on scrapes**: each `forge.Telemetry` metrics pipeline the agent pulls gets `k8s.cluster.name` and `k8s.node.name` (the agent pulls only its own node's pods, so that is the scraped pod's node), so a scraped row joins the inventory's Nodes.

The rows are logs, so `signals.logs = False` with `kubernetes_inventory` is refused.

More resources, CRDs too: `observability/destination/inventory-objects`.

## Secrets must resolve

On a cluster the headers Secret lives in `agent.namespace`, and nothing in forge creates it for a real env. The Bundle must say who provides it, or the render is refused:

```python
required_secrets = [forge.ExternalSecret {
    name = "otlp-auth", namespace = "forge-observability", keys = ["headers"],
    reason = "OTLP destination credentials",
}]
```

The deploy preflight checks it exists in the cluster. For a local k3d env use a `rendered_secrets` entry in that namespace. For the local forwarder the value is the secret-store key: `forge secret set --env dev <key>` (value on stdin); `forge env up` refuses to start without it.

## Logs: one path

If the node agent (cluster) or the local collector (host) ships logs, leave `OTEL_LOGS_EXPORTER` unset. Setting it to `otlp` while `signals.logs` is on is refused at render (every line would be stored twice). Turn `signals.logs` off to ship logs from the app instead.

A line read from stdout has no SDK resource of its own, so every JSON line carries the process resource under `"resource"`: `service.name`, `service.version`, `service.namespace`, `deployment.environment.name` and `service.instance.id`. These are the values the traces and metrics carry (Setup's resource), pre-encoded once per logger. The collectors forge renders (node agent, local forwarder, `deploy/observability/otel-collector.yaml`) lift those keys into the log record's **resource**. A key a trusted source already set wins: the pod's labels on a cluster, the file's path locally. A line without the object is unchanged and has **no version**: a panic, a runtime fatal error, plain text, an image forge did not build. Text output (`LOG_FORMAT=text`) is not stamped. Pass `observe.NewLogHandler` the `Config` you pass `Setup`.

## Hosted dev telemetry (`dev_telemetry`)

A LOCAL env's stack (`forge env up`) can store its telemetry in the org's hosted store instead of the local ClickStack. `observability.dev_telemetry` declares it:

| Value | Meaning |
|---|---|
| `"auto"` (default) | hosted when the env declares a `control_plane` AND a Reliant credential exists; otherwise local. Any failure on the way (control plane unreachable, `Unimplemented`, the org switch off, the gate excluding the org, the per-user instance cap (`dev_instance_limit`), a session it does not see live) falls back to local with the reason printed |
| `"hosted"` | the same, but a failure fails `env up` instead of falling back |
| `"local"` | always the local ClickStack |

`forge env up --telemetry=auto|hosted|local` and `FORGE_DEV_TELEMETRY` override the declaration, and `local` from any of the three wins: it is the opt-out. An org admin can also switch dev telemetry off for the org.

The stack is the **instance**: its session (one per env, host and worktree) is reported live, the control plane mints two 1-hour tokens for it (`MintLocalTelemetryToken`), and forge writes them to `.forge/obs/otlp-headers` and `.forge/obs/otlp-headers-browser` (0600, gitignored). The instance id in the record is the control plane's (the mint response's `instance.id`), not forge's local session id. A **telemetry keeper** (`forge env telemetry-keeper`, `.forge/logs/<env>/telemetry-keeper.log`) runs as one of the stack's tracked processes, detached or not: it heartbeats the session every minute and, on its own timer, renews both tokens at half-life (a refusal is retried from 15s, doubling to 5m), and `forge env down` stops it with the stack. A run that ends local (by choice, fallback or a failed `hosted` setup) first stops the env's running keeper and waits for it, then records `local` and removes any token a previous hosted run left; a keeper also stops itself once `backend-<env>.json` no longer records its instance. A failed renewal is silent: the app is never affected, and exports are dropped once the token expires. The decision is recorded in `.forge/obs/backend-<env>.json` for `forge obs`, and `forge env status <env>` prints `telemetry: hosted (org …, instance …, 3d)`, `local (<reason>)` or `not delivering (…)`. The first hosted run in a project prints what is sent, where, for how long, and how to opt out.

In hosted mode:

- No local collector, forwarder, profiles collector or Alertmanager starts, so a host-only env needs no Docker.
- Host processes get `OTEL_EXPORTER_OTLP_ENDPOINT=<hosted edge>`, `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, `OTEL_EXPORTER_OTLP_HEADERS_FILE=<abs>/.forge/obs/otlp-headers` and `OTEL_LOGS_EXPORTER=otlp` (no collector tails log files). A transport you exported or declared wins whole. Infra processes' logs (postgres, nats) are not collected. Profiles are off.
- Frontend dev servers get the edge as `OTEL_EXPORTER_OTLP_ENDPOINT` and the browser token file as `FORGE_OTEL_HEADERS_FILE`. The scaffolded `/_otel` proxy is the runtime's (`@reliantlabs/forge-web-runtime`; Vite: the `forgeOtelProxy()` plugin from `/vite`; Next.js: `startOtelRelay()` from `/otel-proxy`, a loopback relay behind the dev rewrite). It attaches the token per request, server side, and forwards only a same-origin page's `POST /_otel/v1/{traces,logs,metrics}` with a body up to 8 MiB: an `Origin` that does not name the host the browser addressed (or none, or a duplicated or malformed `Origin`/host header, or `Sec-Fetch-Site` other than `same-origin`) is 403, before the method is checked, another method 405, another path 404, a bigger body 413, and none reaches the edge. Loopback is not required, so a preview URL, tunnel or LAN address works. Of the page's headers only `content-type` and `content-encoding` are forwarded. A project already on the runtime proxy gets fixes with `npm update @reliantlabs/forge-web-runtime`. A frontend scaffolded earlier owns a hand-written proxy that forwards any path and method with the token: replace it, after `npm install @reliantlabs/forge-web-runtime@latest`. In `vite.config.ts`: delete the `FORGE_OTEL_HEADERS_FILE` block, `OTEL_UPSTREAM` and the `"/_otel"` entry under `server.proxy`; import `forgeOtelProxy` beside `forgeRuntimeConfig` and add `forgeOtelProxy({ upstream: OTEL_ENDPOINT })` to `plugins`. In `next.config.ts`: drop the `node:http`/`node:https` imports, import `startOtelRelay` from `@reliantlabs/forge-web-runtime/otel-proxy`, replace everything from `const otelHeadersFile` to the end of `devOtelUpstream` with `let otelRelay: Promise<string> | undefined; const devOtelUpstream = () => (otelRelay ??= startOtelRelay({ upstream: otelUpstream }).catch(() => ""));`, and return the `/_otel` rewrite only when `otel` is non-empty (`` ...(otel ? [{ source: "/_otel/:path*", destination: `${otel}/:path*` }] : []) ``).

**A container-free env** (host processes and `forge.HostInfra` only — no compose workload, so no ClickStack) needs no `local_port` and no `destination`: `dev_telemetry` decides alone. Hosted, it ships as above. Local — declared, `--telemetry=local`, or the `auto` fallback of a signed-out developer — exports nothing: host processes get no `OTEL_EXPORTER_OTLP_ENDPOINT` (so nothing retries a dead port; trace context still propagates), frontends get `<prefix>OTEL_ENDPOINT=off`, `env up` says so once, and `forge obs` answers "this env has no local store" at once instead of calling docker. To keep a local store there, declare the scaffold's `clickstack` compose workload and `local_port` (that needs Docker). The control plane is optional for such a stack: signed out or with the control plane down, `env up` still runs it, with no presence row, local telemetry, and no release pins from the hosted ledger.

        observability = forge.Observability {dev_telemetry = "auto"}   # reliant's dev: no Docker, no local_port

Retention is declared on the same `retention` block: `traces_days`, `metrics_days`, `logs_days`, `browser_days`, and per-service `overrides = [forge.RetentionOverride {service = "worker", signal = "logs", days = 1}]` (`signal` is traces, metrics, logs or browser; `days` ≥ 1). The control plane clamps each to [1, the plan cap], and 0 means its dev default (3 days).

Database spans never record bind values: the driver tracer (`pkg/observe/dbtrace`) replaces every literal with `?`, and the ORM's own spans record the statement with `?` placeholders. A literal you write into SQL text by hand reaches an ORM span on a pool that is not driver-traced. Anything your code logs is sent as is, scrubbed for credential shapes at the gateway.

## Rotating a credential without a restart

`OTEL_EXPORTER_OTLP_HEADERS` is read once, so a token that gets renewed would need a pod restart. Point `OTEL_EXPORTER_OTLP_HEADERS_FILE` at a mounted Secret instead (a Secret **volume**, never `subPath`, which the kubelet never refreshes; the file holds e.g. `authorization=Bearer <token>`). All four signals (traces, metrics, logs, profiles; HTTP and gRPC) take their headers from it **per request**:

- The file is re-stat'ed at most every 5s (one stat per interval per process, shared by all signals) and re-read only when it changed. There is no watcher goroutine.
- **Precedence:** a header named in `OTEL_EXPORTER_OTLP_HEADERS` (or the signal's own `…_<SIGNAL>_HEADERS`, which replaces the general one for that signal) is never overridden by the file; the file supplies the rest. Pick one place for the credential.
- A missing, unreadable or empty file means the export goes out **without** the file's headers (the collector decides whether that is acceptable) and logs one `WARN` per minute. It never fails a call, blocks the app or crashes. A removed file stops sending its last token. A file that appears later is picked up.
- Rotate with overlap: have the receiver accept old and new, swap the file, then drop the old. The kubelet needs about a minute to refresh a Secret volume.

On a cluster, the node agent does the same for the **destination** with `destination.token_secret` (above): `bearertokenauth{filename}` reads the mounted token and re-reads it on change (verified against contrib 0.162 with a kubelet-style symlink swap, in `pkg/observe`'s `RUN_HEADERS_FILE_SMOKE=1` integration test).

## Recipes

- **Local only (the scaffold default):** `observability = forge.Observability {local_port = _otlp_http_port}`.
- **Dev machine → your backend:** set `_destination` in `deploy/kcl/dev/main.k`, `forge secret set --env dev OTLP_HEADERS`.
- **Staging/prod cluster → your backend:** declare `destination`, the `required_secrets` entry above, and bind workloads to `OnCluster`.
- **Hosted:** declare `observability = forge.Observability {destination = ...}` only if you want the contract's protocol/signal switches; the endpoint is the platform's.
- **Off:** leave `observability` unset.
