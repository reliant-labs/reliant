---
name: deploy/byo-yaml
description: Getting your own Kubernetes YAML into an env's bundle — forge.Manifests (literal objects), HelmChart delivery = "bundle" (your app's chart), forge.Generated (kustomize/jsonnet/any command that prints YAML).
---

# Bringing your own YAML

A real env deploys ONE bundle per env, applied by its reconciler or by forge.
Anything not in the bundle does not deploy there. Three ways to put your own objects in it, all
placed the same way (own `cluster`/`namespace`, stamped
`forge.dev/workload = <name>`, so `--target <name>` selects them and
`Bundle.overrides` can patch them). `forge env render`, `env shape`, a local
env's direct apply and the bundle all see the same objects.

## 1. Literal objects: `forge.Manifests`

```kcl
manifests = [forge.Manifests {
    name = "issuer"                    # optional: its own --target
    cluster = "k3d-dev"                # default: the primary cluster
    objects = [_cluster_issuer, _config_map]
}]
```

**Release-stamping a CRD.** `stamp_release = True` attributes every object of
the group to the release it shipped in, as forge does its own workloads: the
label `app.kubernetes.io/version` and the annotation `forge.dev/release` (the
release), and the annotation `forge.dev/release-inputs`, a JSON
`{slot: "sha256:<hex>"}` of the `release_inputs` whose ref (as the release
binds it) is digest-pinned. A key the object already sets wins; default off.

```kcl
forge.Manifests {
    name = "support-assistant"
    namespace = "ml"
    stamp_release = True
    release_inputs = {"input:support-assistant": "oci://registry.example.com/models/support@sha256:…"}
    objects = [_inference_service]    # serving.kserve.io/v1beta1 InferenceService, your YAML
}
```

It stamps the objects only, never their pods: forge cannot know an arbitrary
CRD's pod template, and injects no OTel env. For traces to carry the release,
set `OTEL_RESOURCE_ATTRIBUTES` with `service.version=<release>` in the
predictor container's env yourself.

## 2. Your app's Helm chart: `HelmChart.delivery = "bundle"`

```kcl
helm_charts = [forge.HelmChart {
    name = "shop"
    repo = "https://charts.acme.dev"
    chart = "shop"
    version = "1.4.2"                  # pinned, like every chart
    namespace = "shop"
    values = {replicas = 3}
    delivery = "bundle"                # default "bootstrap"
}]
```

`helm template --skip-crds` runs at build time; the output ships in the
bundle. Default `"bootstrap"` is for PLATFORM charts (cert-manager, Envoy
Gateway, CNPG): installed by `forge env deploy <env> --target <name>`, kept OUT
of the bundle because a reconciler's prune would delete its CRDs and orphan
their data. A bundled chart may not set `crds`.

Charts are applied one after another in the order `helm_charts` lists them,
whichever cluster each goes to. An env with charts on several clusters can
apply the clusters at the same time:

```kcl
helm_chart_order = "per_cluster"       # default "declared"
```

The listed order then holds within each cluster only. Declare it only when no
chart needs something a chart on another cluster installs, such as an image
registry: the one that needs it may go first, and a first install fails.

A `forge.Install` in a `forge.MLStack` (`Bundle.ml_stacks`, kcl/ml.k) lowers
to one of these on the stack's cluster, by its chart's `delivery`, with every
object labelled `forge.dev/component-owner = <project>.<env>`; a bundle
Install also gets its Namespace rendered unless the env declares it.

## 3. Anything that prints YAML: `forge.Generated`

```kcl
generated = [forge.Generated {
    name = "edge"                      # its --target
    command = ["kustomize", "build", "deploy/edge"]   # argv, not a shell string
    dir = "."                          # optional, relative to the project root
    cluster = "k3d-dev"                # optional, as Manifests
    namespace = "edge"                 # optional: for namespaced objects naming none
}]
```

stdout is parsed as a multi-document YAML stream. A non-zero exit, unparsable
YAML, or an object without `apiVersion`/`kind` fails the render naming the
generator. **The command must be deterministic**: the bundle digest is its
identity, so a timestamp or random value cuts a new bundle every build. Pin tool
versions and inputs.

## Hosted envs

An env with `forge.OnHosted` workloads refuses a bundled chart or a
`Generated` at render: the control plane admits only Workload, ManagedDatabase
and StaticSite there.
