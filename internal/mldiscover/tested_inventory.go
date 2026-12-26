package mldiscover

// InventoryObject is one forge.InventoryObject (kcl/schema.k; the agent
// record's pkg/deploy.InventoryObject): a resource the cluster collector
// reads, with the fields, labels and lists its rows ship. The JSON names
// are the KCL attributes, so a skill's evaluated declarations compare to
// it directly.
type InventoryObject struct {
	// Group is the API group, "" for the core group.
	Group    string `json:"group,omitempty"`
	Resource string `json:"resource"`
	// Mode is "watch" (KCL's default) or "pull".
	Mode          string          `json:"mode"`
	LabelSelector string          `json:"label_selector,omitempty"`
	Fields        []string        `json:"fields,omitempty"`
	Labels        []string        `json:"labels,omitempty"`
	Lists         []InventoryList `json:"lists,omitempty"`
}

// InventoryList is one forge.InventoryList: a list of maps shipped element
// by element, at most Max of them (KCL's default is DefaultInventoryListMax).
type InventoryList struct {
	Path   string          `json:"path"`
	Fields []string        `json:"fields,omitempty"`
	Max    int             `json:"max"`
	Lists  []InventoryList `json:"lists,omitempty"`
}

// DefaultInventoryListMax is forge.InventoryList.max's default.
const DefaultInventoryListMax = 8

// AddOnInventory is what Reliant reads of one add-on: the inventory
// objects its runs and queues are derived from, declared on a cluster only
// where the add-on runs (a CRD the API server does not serve stops the
// cluster collector at startup).
type AddOnInventory struct {
	Kind string
	// Brings names the add-on kinds this one installs with it, whose
	// objects it declares too: Kubeflow Trainer brings JobSet.
	Brings  []string
	Objects []InventoryObject
}

// TestedInventory is the one source of the inventory objects of forge's ML
// add-ons, in the order a declaration lists them. The deploy/training and
// deploy/ray skills declare exactly these (internal/templates
// TestMLSkillsDeclareTheTestedInventory), `forge ml discover` writes them
// for the add-ons its proposal adopts or installs, and pkg/deploy's
// collector goldens and size guards render them. No resource is in two
// add-ons' lists, so their union never declares one twice (the inventory
// refuses a resource declared twice: k8s.resource.name is the plural).
var TestedInventory = []AddOnInventory{
	{Kind: KindKueue, Objects: []InventoryObject{
		{Group: "kueue.x-k8s.io", Resource: "workloads", Mode: "watch",
			Fields: []string{"spec.queueName", "spec.priority", "spec.priorityClassName", "spec.active", "status.admission.clusterQueue", "status.requeueState.count"},
			Labels: []string{"kueue.x-k8s.io/queue-name"},
			Lists: []InventoryList{inventoryOwners,
				{Path: "spec.podSets", Fields: []string{"name", "count"}, Max: 8},
				{Path: "status.admission.podSetAssignments", Fields: []string{"name", "count", "flavors", "resourceUsage"}, Max: 8},
				{Path: "status.schedulingStats.evictions", Fields: []string{"reason", "underlyingCause", "count"}, Max: 8},
				// A quantity map ships whole, as a Node's capacity does.
				{Path: "status.resourceRequests", Fields: []string{"name", "resources"}, Max: 8},
			}},
		{Group: "kueue.x-k8s.io", Resource: "clusterqueues", Mode: "watch",
			Fields: []string{"spec.cohort", "spec.cohortName", "spec.queueingStrategy", "spec.stopPolicy",
				"spec.preemption.withinClusterQueue", "spec.preemption.reclaimWithinCohort",
				"status.pendingWorkloads", "status.admittedWorkloads"},
			Lists: []InventoryList{
				{Path: "spec.resourceGroups", Max: 2, Lists: []InventoryList{
					{Path: "flavors", Fields: []string{"name"}, Max: 4, Lists: []InventoryList{
						{Path: "resources", Fields: []string{"name", "nominalQuota", "borrowingLimit", "lendingLimit"}, Max: 4}}}}},
				{Path: "status.flavorsUsage", Fields: []string{"name"}, Max: 8, Lists: []InventoryList{
					{Path: "resources", Fields: []string{"name", "total", "borrowed"}, Max: 4}}},
			}},
		{Group: "kueue.x-k8s.io", Resource: "localqueues", Mode: "watch", Fields: []string{"spec.clusterQueue"}},
	}},
	{Kind: KindJobSet, Objects: []InventoryObject{
		{Group: "jobset.x-k8s.io", Resource: "jobsets", Mode: "watch",
			Fields: []string{"spec.failurePolicy.maxRestarts", "spec.suspend", "status.restarts", "status.restartsCountTowardsMax", "status.terminalState"},
			Lists:  []InventoryList{inventoryOwners, {Path: "status.replicatedJobsStatus", Fields: inventoryJobStatus, Max: 8}}},
		// A JobSet's Jobs and pods, by its label: core resources, but only
		// a JobSet makes them.
		{Group: "batch", Resource: "jobs", Mode: "watch", LabelSelector: inventoryJobSetSelector,
			Fields: []string{"status.startTime", "status.completionTime", "status.active", "status.failed", "status.succeeded", "status.ready"},
			Labels: inventoryJobSetLabels,
			Lists:  []InventoryList{inventoryOwners}},
		{Resource: "pods", Mode: "watch", LabelSelector: inventoryJobSetSelector,
			Fields: []string{"spec.nodeName", "status.phase", "status.reason", "status.startTime"},
			Labels: append(append([]string{}, inventoryJobSetLabels...), "batch.kubernetes.io/job-completion-index"),
			Lists: []InventoryList{
				{Path: "spec.containers", Fields: []string{"name", "image", "resources.requests", "resources.limits"}, Max: 8},
				{Path: "status.containerStatuses", Fields: []string{"name", "restartCount", "ready", "imageID", "state.running.startedAt",
					"state.terminated.reason", "state.terminated.exitCode", "state.terminated.startedAt", "state.terminated.finishedAt",
					"lastState.terminated.reason", "lastState.terminated.exitCode", "lastState.terminated.finishedAt"}, Max: 8},
			}},
	}},
	{Kind: KindKubeflowTrainer, Brings: []string{KindJobSet}, Objects: []InventoryObject{
		{Group: "trainer.kubeflow.org", Resource: "trainjobs", Mode: "watch",
			Fields: []string{"spec.runtimeRef.name", "spec.runtimeRef.kind", "spec.trainer.numNodes", "spec.trainer.numProcPerNode", "spec.trainer.image", "spec.suspend"},
			Lists:  []InventoryList{{Path: "status.jobsStatus", Fields: inventoryJobStatus, Max: 8}}},
	}},
	{Kind: KindKubeRay, Objects: []InventoryObject{
		{Group: "ray.io", Resource: "rayjobs", Mode: "watch",
			Fields: []string{"spec.suspend", "spec.backoffLimit", "spec.shutdownAfterJobFinishes", "spec.submissionMode",
				"status.jobStatus", "status.jobDeploymentStatus", "status.reason", "status.rayClusterName", "status.jobId",
				"status.startTime", "status.endTime", "status.failed", "status.succeeded"},
			Labels: []string{"kueue.x-k8s.io/queue-name"}},
		// A RayCluster's status.state is refused by the inventory (and
		// deprecated upstream): its conditions ship with every row.
		{Group: "ray.io", Resource: "rayclusters", Mode: "watch",
			Fields: []string{"spec.rayVersion", "spec.suspend", "status.reason",
				"status.desiredWorkerReplicas", "status.readyWorkerReplicas", "status.availableWorkerReplicas",
				"status.desiredCPU", "status.desiredGPU", "status.desiredMemory"},
			Labels: []string{"kueue.x-k8s.io/queue-name", "ray.io/originated-from-crd"},
			Lists:  []InventoryList{inventoryOwners, {Path: "spec.workerGroupSpecs", Fields: []string{"groupName", "replicas", "minReplicas", "maxReplicas"}, Max: 4}}},
	}},
}

var (
	inventoryOwners         = InventoryList{Path: "metadata.ownerReferences", Fields: []string{"apiVersion", "kind", "name", "uid"}, Max: 4}
	inventoryJobStatus      = []string{"name", "ready", "succeeded", "failed", "active", "suspended"}
	inventoryJobSetSelector = "jobset.sigs.k8s.io/jobset-name"
	inventoryJobSetLabels   = []string{"jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt",
		"jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index"}
)

// TestedInventoryFor is an add-on kind's row of TestedInventory, if forge
// declares objects for it.
func TestedInventoryFor(kind string) (AddOnInventory, bool) {
	for _, a := range TestedInventory {
		if a.Kind == kind {
			return a, true
		}
	}
	return AddOnInventory{}, false
}

// InventoryObjectsFor is every object declared where kind runs: those of
// the add-ons it brings first, then its own.
func InventoryObjectsFor(kind string) []InventoryObject {
	a, ok := TestedInventoryFor(kind)
	if !ok {
		return nil
	}
	var out []InventoryObject
	for _, b := range a.Brings {
		out = append(out, InventoryObjectsFor(b)...)
	}
	return append(out, a.Objects...)
}

// InventoryResource is the object of TestedInventory for a resource plural.
func InventoryResource(resource string) (InventoryObject, bool) {
	for _, a := range TestedInventory {
		for _, o := range a.Objects {
			if o.Resource == resource {
				return o, true
			}
		}
	}
	return InventoryObject{}, false
}
