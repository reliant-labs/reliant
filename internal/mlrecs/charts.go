package mlrecs

import (
	"sort"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// Chart is an upstream helm chart a fix installs, pinned. Propose writes it
// as the forge.HelmChart of a forge.Install.
type Chart struct {
	// Kind is the component kind it installs (mldiscover.Kind*).
	Kind string `json:"kind"`
	// Name is the HelmChart's name: its `--target` selector.
	Name string `json:"name"`
	// Repo is a chart repository URL (Chart names the chart in it), or OCI
	// the full OCI reference. Exactly one is set.
	Repo  string `json:"repo,omitempty"`
	Chart string `json:"chart,omitempty"`
	OCI   string `json:"oci,omitempty"`
	// Version is the pinned chart version.
	Version string `json:"version"`
	// Delivery is the forge.HelmChart delivery: "bundle" (reconciled with
	// the env) or "bootstrap" (a chart that ships CRDs, applied with
	// `forge env deploy <env> --target <name>`).
	Delivery string `json:"delivery"`
	// Docs is the upstream documentation.
	Docs string `json:"docs"`
	// Namespace is the namespace forge tested the chart in; "" renders it
	// into the proposal's namespace (ProposeOptions.Namespace).
	Namespace string `json:"namespace,omitempty"`
	// Values is the tested values overlay as KCL source, written verbatim
	// (mldiscover.TestedChart.Values); "" for the values chartValues builds.
	Values string `json:"values,omitempty"`
	// Note says what the tested values do and what the chart brings.
	Note string `json:"note,omitempty"`
}

// charts is every chart a fix may install. KubeRay is adopt-only by policy:
// its Install is proposed only by the ray-operator-missing finding (Ray
// objects nothing reconciles), always commented out, and always with the
// `reason` the KCL requires of an adopt-only kind (adoptOnly).
//
// Verified 2026-11-25 against upstream, each the newest release then:
//
//	helm search repo deliveryhero/node-problem-detector   (https://charts.deliveryhero.io/)  2.3.14, app v0.8.19
//	helm search repo dcgm/dcgm-exporter                    (https://nvidia.github.io/dcgm-exporter/helm-charts)  4.9.0
//	helm show chart oci://registry.k8s.io/jobset/charts/jobset     0.13.1 (sha256:811c65a9…)
//	helm show chart oci://ghcr.io/spegel-org/helm-charts/spegel    0.8.2  (sha256:2449e91c…)
//
// Kueue, Kubeflow Trainer and KubeRay are the rows of forge's tested-version
// table (mldiscover.TestedCharts: version, namespace and values), so a
// proposal installs exactly what the deploy/training and deploy/ray skills
// document.
//
// Moving a pin is a deliberate edit here (or in TestedCharts);
// TestChartsArePinned fails a chart with no version.
var charts = []Chart{
	{Kind: mldiscover.KindNodeProblemDetector, Name: "node-problem-detector", Delivery: "bundle",
		Repo: "https://charts.deliveryhero.io/", Chart: "node-problem-detector", Version: "2.3.14",
		Docs: "https://github.com/kubernetes/node-problem-detector"},
	{Kind: mldiscover.KindDCGMExporter, Name: "dcgm-exporter", Delivery: "bundle",
		Repo: "https://nvidia.github.io/dcgm-exporter/helm-charts", Chart: "dcgm-exporter", Version: "4.9.0",
		Docs: "https://github.com/NVIDIA/dcgm-exporter"},
	tested(mldiscover.KindKueue, "https://kueue.sigs.k8s.io/docs/overview/"),
	{Kind: mldiscover.KindJobSet, Name: "jobset", Delivery: "bootstrap",
		OCI: "oci://registry.k8s.io/jobset/charts/jobset", Version: "0.13.1",
		Docs: "https://jobset.sigs.k8s.io/"},
	{Kind: mldiscover.KindSpegel, Name: "spegel", Delivery: "bundle",
		OCI: "oci://ghcr.io/spegel-org/helm-charts/spegel", Version: "0.8.2",
		Docs: "https://spegel.dev/docs/getting-started/"},
	tested(mldiscover.KindKubeflowTrainer, "https://www.kubeflow.org/docs/components/trainer/"),
	tested(mldiscover.KindKubeRay, "https://docs.ray.io/en/latest/cluster/kubernetes/index.html"),
}

// adoptOnly are the kinds kcl/ml.k's _ML_ADOPT_ONLY refuses to Install
// without a `reason`: every Install of one a proposal writes carries one.
var adoptOnly = map[string]bool{mldiscover.KindKubeRay: true}

// tested is the chart of a tested-version row: an operator with CRDs, so a
// bootstrap chart.
func tested(kind, docs string) Chart {
	t, ok := mldiscover.TestedChartFor(kind)
	if !ok {
		panic("mlrecs: no tested chart for " + kind)
	}
	return Chart{Kind: kind, Name: t.Name, Delivery: DeliveryBootstrap, OCI: t.OCI, Repo: t.Repo, Chart: t.Chart, Version: t.Version,
		Docs: docs, Namespace: t.Namespace, Values: t.Values, Note: t.Note}
}

// jobsetOff is the Kubeflow Trainer values that leave its bundled JobSet
// out, for a cluster where JobSet already runs (deploy/training).
const jobsetOff = "{jobset = {install = False}}"

// Charts returns the pinned chart table, sorted by kind.
func Charts() []Chart {
	out := append([]Chart(nil), charts...)
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// Delivery values.
const (
	DeliveryBundle    = "bundle"
	DeliveryBootstrap = "bootstrap"
)

// ChartFor returns the pinned chart that installs kind.
func ChartFor(kind string) (Chart, bool) {
	for _, c := range charts {
		if c.Kind == kind {
			return c, true
		}
	}
	return Chart{}, false
}

// gpuXidMonitor is the node-problem-detector kernel-log monitor the NPD fix
// adds: it sets the GPUProblem condition on an NVIDIA Xid that means the
// GPU needs a reset or RMA (48 DBE, 64 row-remap failure, 74 NVLink, 79
// fallen off the bus, 94/95 contained/uncontained ECC, 119/120 GSP, 140
// unrecovered ECC). Character classes stand in for escaped parentheses so
// the JSON survives a KCL string unescaped.
const gpuXidMonitor = `{
  "plugin": "kmsg",
  "logPath": "/dev/kmsg",
  "lookback": "5m",
  "bufferSize": 10,
  "source": "gpu-xid-monitor",
  "conditions": [
    {"type": "GPUProblem", "reason": "NoGPUXid", "message": "no fatal NVIDIA Xid in the kernel log"}
  ],
  "rules": [
    {"type": "permanent", "condition": "GPUProblem", "reason": "NVIDIAXid", "pattern": "NVRM: Xid [(][^)]*[)]: (48|64|74|79|94|95|119|120|140),.*"}
  ]
}
`

// chartValues are the helm values each install writes, as data in the
// user's ml.k (theirs to edit). Values that depend on the cluster are added
// in Propose. full adds what forge's recommendations need beyond the
// chart's defaults (NPD's GPU Xid monitor, DCGM's profiling, ECC, NVLink
// and throttle fields with Kubernetes enrichment); without it the values
// are the chart's own monitors and counters.
func chartValues(kind string, full bool) map[string]any {
	switch kind {
	case mldiscover.KindNodeProblemDetector:
		if !full {
			return map[string]any{"settings": map[string]any{"log_monitors": []any{
				"/config/kernel-monitor.json",
				"/config/docker-monitor.json",
			}}}
		}
		return map[string]any{
			"settings": map[string]any{
				"custom_monitor_definitions": map[string]any{"gpu-xid-monitor.json": gpuXidMonitor},
				"log_monitors": []any{
					"/config/kernel-monitor.json",
					"/config/docker-monitor.json",
					"/custom-config/gpu-xid-monitor.json",
				},
			},
		}
	case mldiscover.KindDCGMExporter:
		v := map[string]any{
			// forge scrapes the exporter itself; the chart's ServiceMonitor
			// needs the Prometheus Operator's CRDs.
			"serviceMonitor": map[string]any{"enabled": false},
			// GPU nodes are usually tainted (GKE taints nvidia.com/gpu).
			"tolerations": []any{map[string]any{"operator": "Exists"}},
		}
		if full {
			// Chart 4.9.0's config.metrics entry, repeated whole (helm
			// replaces lists), listing fields instead of a file.
			fields := make([]any, 0, len(mldiscover.ForgeDCGMFields))
			for _, f := range mldiscover.ForgeDCGMFields {
				fields = append(fields, map[string]any{"name": f.Name, "prometheus_type": f.Type, "help": f.Help})
			}
			v["config"] = map[string]any{"metrics": []any{map[string]any{
				"name":       "default",
				"every":      "30s",
				"enrichment": map[string]any{"kubernetes": "auto", "container": false, "dra": false, "hpc_jobs": false},
				"fields":     fields,
			}}}
		}
		return v
	}
	return nil
}
