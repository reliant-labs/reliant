package mldiscover

// TestedChart is one row of forge's tested-version table (ml-mvp §1.5): the
// chart a forge.Install of an add-on pins, at the version forge tested,
// with the values the tested setup needs. It is data: the deploy/training
// and deploy/ray skills' examples use exactly these rows
// (TestSkillsPinTheTestedCharts), and `forge ml discover` proposes an
// Install from them for a kind it does not find.
type TestedChart struct {
	// Kind is the forge.Install kind (KindKueue, KindKubeflowTrainer, …).
	Kind string
	// Name is the HelmChart name (its `forge env deploy --target`).
	Name string
	// OCI is the chart's OCI reference; Repo and Chart are the chart
	// repository URL and the chart in it, for a project that publishes no
	// OCI chart (KubeRay). Exactly one of OCI and Repo is set.
	OCI       string
	Repo      string
	Chart     string
	Version   string
	Namespace string
	// Values is the tested values overlay, as KCL source for
	// forge.HelmChart.values ("" for none).
	Values string
	// Note says what the row's values do and what it brings with it.
	Note string
	// Metrics is the scrape of the add-on's own metrics endpoint, which
	// the tested values turn on (nil for none).
	Metrics *TestedMetrics
}

// TestedMetrics is how a forge.Telemetry scrapes an add-on: the pods by
// Selector (a found workload's own selector wins), Port, and Allow, the
// forge.MetricsScrape allow pattern (one anchored RE2).
type TestedMetrics struct {
	Selector map[string]string
	Port     int32
	Allow    string
}

// TestedCharts is the tested-version table, one row per add-on.
var TestedCharts = []TestedChart{
	{
		Kind: KindKueue, Name: "kueue", OCI: "oci://registry.k8s.io/kueue/charts/kueue", Version: "0.21.0", Namespace: "kueue-system",
		Values: `{managerConfig = {mode = "structured", structuredOverrides = {
    integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "ray.io/rayjob", "ray.io/raycluster", "pod", "deployment"]}
    waitForPodsReady = {timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}
}}}`,
		Note: "TrainJob, JobSet, RayJob, RayCluster, batch Job, Pod and Deployment integrations; all-or-nothing admission with PodsReadyTimeout evictions requeued (5 tries)",
	},
	{
		Kind: KindKubeflowTrainer, Name: "kubeflow-trainer", OCI: "oci://ghcr.io/kubeflow/charts/kubeflow-trainer", Version: "2.4.0", Namespace: "kubeflow-system",
		Note: "brings JobSet 0.13.0 as a subchart (jobset.install); set jobset = {install = False} where JobSet is adopted. No built-in runtimes (their installer is a hook Job): declare a ClusterTrainingRuntime",
	},
	{
		// KubeRay publishes no OCI chart (checked 2026-12-15: its
		// kuberay-helm repo releases through chart-releaser to GitHub
		// Pages only), so the row pins the chart repository.
		Kind: KindKubeRay, Name: "kuberay-operator", Repo: "https://ray-project.github.io/kuberay-helm/", Chart: "kuberay-operator",
		Version: "1.8.0", Namespace: "kuberay-system",
		Values: `{webhooks = {enabled = False}, metrics = {enabled = True, serviceMonitor = {enabled = False}}}`,
		Note:   "webhooks off (they would need cert-manager); operator metrics on :8080 with no ServiceMonitor (forge scrapes it through a forge.Telemetry)",
		Metrics: &TestedMetrics{
			Selector: map[string]string{"app.kubernetes.io/name": "kuberay-operator"},
			Port:     8080, Allow: "kuberay_.*",
		},
	},
}

// TestedChartFor is the tested row of an add-on kind, if forge has one.
func TestedChartFor(kind string) (TestedChart, bool) {
	for _, c := range TestedCharts {
		if c.Kind == kind {
			return c, true
		}
	}
	return TestedChart{}, false
}
