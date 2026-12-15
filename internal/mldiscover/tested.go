package mldiscover

// TestedChart is one row of forge's tested-version table (ml-mvp §1.5): the
// chart a forge.Install of an add-on pins, at the version forge tested,
// with the values the tested setup needs. It is data: the deploy/training
// skill's example uses exactly these rows (TestTrainingSkillPinsTheTestedCharts),
// and `forge ml discover` is to propose an Install from them for a kind it
// does not find (follow-up of forge#2893).
type TestedChart struct {
	// Kind is the forge.Install kind (KindKueue, KindKubeflowTrainer, …).
	Kind string
	// Name is the HelmChart name (its `forge env deploy --target`).
	Name string
	// OCI is the chart's OCI reference.
	OCI       string
	Version   string
	Namespace string
	// Values is the tested values overlay, as KCL source for
	// forge.HelmChart.values ("" for none).
	Values string
	// Note says what the row's values do and what it brings with it.
	Note string
}

// TestedCharts is the tested-version table, one row per add-on.
var TestedCharts = []TestedChart{
	{
		Kind: KindKueue, Name: "kueue", OCI: "oci://registry.k8s.io/kueue/charts/kueue", Version: "0.21.0", Namespace: "kueue-system",
		Values: `{managerConfig = {mode = "structured", structuredOverrides = {
    integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "pod", "deployment"]}
    waitForPodsReady = {timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}
}}}`,
		Note: "TrainJob, JobSet, batch Job, Pod and Deployment integrations; all-or-nothing admission with PodsReadyTimeout evictions requeued (5 tries)",
	},
	{
		Kind: KindKubeflowTrainer, Name: "kubeflow-trainer", OCI: "oci://ghcr.io/kubeflow/charts/kubeflow-trainer", Version: "2.4.0", Namespace: "kubeflow-system",
		Note: "brings JobSet 0.13.0 as a subchart (jobset.install); set jobset = {install = False} where JobSet is adopted. No built-in runtimes (their installer is a hook Job): declare a ClusterTrainingRuntime",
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
