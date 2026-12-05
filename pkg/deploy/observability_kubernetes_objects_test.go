package deploy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

// trainingObjects are the five objects a training run is derived from
// (Kueue Workloads, JobSets, TrainJobs, and the run's Jobs and Pods), with
// the fields the skill deploy/ml-stack documents for them. They are data:
// the schema knows nothing about training.
func trainingObjects() []InventoryObject {
	owners := InventoryList{Path: "metadata.ownerReferences", Fields: []string{"apiVersion", "kind", "name", "uid"}, Max: 4}
	jobStatus := []string{"name", "ready", "succeeded", "failed", "active", "suspended"}
	jobsetLabels := []string{"jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt",
		"jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index"}
	const sel = "jobset.sigs.k8s.io/jobset-name"
	return []InventoryObject{
		{Group: "kueue.x-k8s.io", Resource: "workloads", Mode: "watch",
			Fields: []string{"spec.queueName", "spec.priority", "spec.priorityClassName", "spec.active", "status.admission.clusterQueue", "status.requeueState.count"},
			Labels: []string{"kueue.x-k8s.io/queue-name"},
			Lists: []InventoryList{owners,
				{Path: "spec.podSets", Fields: []string{"name", "count"}, Max: 8},
				{Path: "status.admission.podSetAssignments", Fields: []string{"name", "count", "flavors", "resourceUsage"}, Max: 8},
				{Path: "status.schedulingStats.evictions", Fields: []string{"reason", "underlyingCause", "count"}, Max: 8},
			}},
		{Group: "jobset.x-k8s.io", Resource: "jobsets", Mode: "watch",
			Fields: []string{"spec.failurePolicy.maxRestarts", "spec.suspend", "status.restarts", "status.restartsCountTowardsMax", "status.terminalState"},
			Lists:  []InventoryList{owners, {Path: "status.replicatedJobsStatus", Fields: jobStatus, Max: 8}}},
		{Group: "trainer.kubeflow.org", Resource: "trainjobs", Mode: "watch",
			Fields: []string{"spec.runtimeRef.name", "spec.runtimeRef.kind", "spec.trainer.numNodes", "spec.trainer.numProcPerNode", "spec.trainer.image", "spec.suspend"},
			Lists:  []InventoryList{{Path: "status.jobsStatus", Fields: jobStatus, Max: 8}}},
		{Group: "batch", Resource: "jobs", Mode: "watch", LabelSelector: sel,
			Fields: []string{"status.startTime", "status.completionTime", "status.active", "status.failed", "status.succeeded", "status.ready"},
			Labels: jobsetLabels,
			Lists:  []InventoryList{owners}},
		{Group: "", Resource: "pods", Mode: "watch", LabelSelector: sel,
			Fields: []string{"spec.nodeName", "status.phase", "status.reason", "status.startTime"},
			Labels: append(append([]string{}, jobsetLabels...), "batch.kubernetes.io/job-completion-index"),
			Lists: []InventoryList{
				{Path: "spec.containers", Fields: []string{"name", "image", "resources.requests", "resources.limits"}, Max: 8},
				{Path: "status.containerStatuses", Fields: []string{"name", "restartCount", "ready", "imageID", "state.running.startedAt",
					"state.terminated.reason", "state.terminated.exitCode", "state.terminated.startedAt", "state.terminated.finishedAt",
					"lastState.terminated.reason", "lastState.terminated.exitCode", "lastState.terminated.finishedAt"}, Max: 8},
			}},
	}
}

func trainingInventorySpec() ObservabilityAgentSpec {
	s := kubernetesInventorySpec()
	inv := *s.KubernetesInventory
	inv.Objects = trainingObjects()
	s.KubernetesInventory = &inv
	return s
}

// The training objects' collector config, goldened: the control plane's e2e
// mirrors it by hand until it pins a forge carrying it.
func TestRenderKubernetesInventoryObjectsGolden(t *testing.T) {
	s := trainingInventorySpec()
	got, err := s.ClusterCollectorConfig(*s.KubernetesInventory)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "cluster_collector_training_objects.golden.yaml")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (regenerate with -update)", err)
	}
	if !bytes.Equal(want, []byte(got)) {
		t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, got)
	}
}

// Declared objects join the receiver after the built-in ones, with their
// selector, namespaces and pull interval.
func TestClusterCollectorReadsDeclaredObjects(t *testing.T) {
	s := kubernetesInventorySpec()
	inv := *s.KubernetesInventory
	inv.Objects = []InventoryObject{
		{Group: "kueue.x-k8s.io", Resource: "clusterqueues", Mode: "pull", Interval: "120s"},
		{Resource: "pods", Mode: "watch", Namespaces: []string{"ml"}, LabelSelector: "a=b"},
	}
	cfgYAML, err := s.ClusterCollectorConfig(inv)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(cfgYAML), &cfg); err != nil {
		t.Fatal(err)
	}
	objs := cfg["receivers"].(map[string]any)["k8sobjects"].(map[string]any)["objects"].([]any)
	got, _ := json.Marshal(objs[4:])
	want := `[{"group":"kueue.x-k8s.io","interval":"120s","mode":"pull","name":"clusterqueues"},{"label_selector":"a=b","mode":"watch","name":"pods","namespaces":["ml"]}]`
	if string(got) != want {
		t.Errorf("declared objects = %s, want %s", got, want)
	}
	// Every statement a declared object adds is scoped to its rows.
	base := map[string]bool{}
	for _, st := range inventoryStatements(nil) {
		base[st.(string)] = true
	}
	var exclusions []string
	for _, o := range trainingObjects() {
		exclusions = append(exclusions, `log.attributes["k8s.resource.name"] != `+strconv.Quote(o.Resource))
	}
	for _, st := range inventoryStatements(trainingObjects()) {
		s := st.(string)
		// Global statements now exclude every declared resource; the
		// unguarded statement must still be exactly a built-in statement.
		global := strings.TrimSuffix(s, " and "+strings.Join(exclusions, " and "))
		global = strings.TrimSuffix(global, " where "+strings.Join(exclusions, " and "))
		if !base[global] && !strings.Contains(s, `log.attributes["k8s.resource.name"] == "`) {
			t.Errorf("declared-object statement not scoped to its resource: %s", s)
		}
	}
}

// The ClusterRole grows by exactly each declared group/resource.
func TestClusterCollectorRBACGrantsDeclaredObjects(t *testing.T) {
	objs, err := RenderObservabilityAgent(trainingInventorySpec(), agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	var grants []string
	for _, o := range objs {
		if o.GetKind() != "ClusterRole" || o.GetName() != "forge-observability-"+ClusterCollectorName {
			continue
		}
		var role rbacv1.ClusterRole
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &role); err != nil {
			t.Fatal(err)
		}
		for _, r := range role.Rules {
			if v := strings.Join(r.Verbs, ","); v != "get,list,watch" {
				t.Errorf("rule %+v grants %s", r, v)
			}
			for _, g := range r.APIGroups {
				for _, res := range r.Resources {
					grants = append(grants, g+"/"+res)
				}
			}
		}
	}
	want := "/nodes,apps/daemonsets,apps/deployments,events.k8s.io/events,kueue.x-k8s.io/workloads,jobset.x-k8s.io/jobsets,trainer.kubeflow.org/trainjobs,batch/jobs,/pods"
	if got := strings.Join(grants, ","); got != want {
		t.Errorf("ClusterRole grants %s, want exactly %s", got, want)
	}
}

func TestInventoryObjectsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		o    InventoryObject
		want string
	}{
		"no resource":     {InventoryObject{Group: "batch", Mode: "watch"}, "resource is required"},
		"bad mode":        {InventoryObject{Resource: "jobs", Mode: "stream"}, "must be watch or pull"},
		"pull interval":   {InventoryObject{Resource: "jobs", Mode: "pull", Interval: "often"}, "not a duration"},
		"builtin":         {InventoryObject{Resource: "nodes", Mode: "watch"}, "already collected"},
		"env":             {InventoryObject{Resource: "pods", Mode: "watch", Lists: []InventoryList{{Path: "spec.containers", Fields: []string{"env"}, Max: 1}}}, `"env"`},
		"args":            {InventoryObject{Resource: "pods", Mode: "watch", Lists: []InventoryList{{Path: "spec.containers", Fields: []string{"args"}, Max: 1}}}, `"args"`},
		"command":         {InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"spec.containers.command"}}, `"command"`},
		"annotations":     {InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"metadata.annotations.x"}}, `"annotations"`},
		"message":         {InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"status.message"}}, `"message"`},
		"nested message":  {InventoryObject{Resource: "pods", Mode: "watch", Lists: []InventoryList{{Path: "status.containerStatuses", Fields: []string{"state.terminated.message"}, Max: 1}}}, `"message"`},
		"note":            {InventoryObject{Group: "events.k8s.io", Resource: "evts", Mode: "watch", Fields: []string{"note"}}, `"note"`},
		"whole spec":      {InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"spec"}}, "whole"},
		"whole template":  {InventoryObject{Resource: "jobs", Mode: "watch", Fields: []string{"spec.template"}}, "whole"},
		"whole container": {InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"spec.containers"}}, "whole"},
		"global list":     {InventoryObject{Resource: "jobs", Mode: "watch", Lists: []InventoryList{{Path: "status.conditions", Fields: []string{"type"}, Max: 1}}}, "already shipped"},
		"list max":        {InventoryObject{Resource: "jobs", Mode: "watch", Lists: []InventoryList{{Path: "status.x", Fields: []string{"a"}, Max: 0}}}, "max"},
		"list fields":     {InventoryObject{Resource: "jobs", Mode: "watch", Lists: []InventoryList{{Path: "status.x", Max: 1}}}, "no fields"},
		"bad segment":     {InventoryObject{Resource: "jobs", Mode: "watch", Fields: []string{`status["x"]`}}, "not an object key"},
	} {
		s := kubernetesInventorySpec()
		inv := *s.KubernetesInventory
		inv.Objects = []InventoryObject{tc.o}
		_, err := s.ClusterCollectorConfig(inv)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, tc.want)
		}
	}
	s := kubernetesInventorySpec()
	inv := *s.KubernetesInventory
	inv.Objects = []InventoryObject{{Resource: "jobs", Mode: "watch"}, {Group: "other", Resource: "jobs", Mode: "watch"}}
	if _, err := s.ClusterCollectorConfig(inv); err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Errorf("a resource declared twice: err = %v", err)
	}
}

// The record kcl/render.k writes with objects decodes whole
// (kcl/tests/positive_observability_kubernetes_inventory_objects.k pins
// the KCL side of the same literal).
func TestKubernetesInventoryObjectsDecodeTheRenderedRecord(t *testing.T) {
	var s ObservabilityAgentSpec
	rec := `{"kubernetesInventory": {"cluster": "gpu", "nodeInterval": "60s", "workloadInterval": "300s", "events": true,
	  "objects": [{"group": "batch", "resource": "jobs", "mode": "pull", "interval": "60s", "namespaces": ["ml"], "labelSelector": "a",
	    "fields": ["status.active"], "labels": ["l"], "lists": [{"path": "metadata.ownerReferences", "fields": ["uid"], "max": 4}]}]}}`
	if err := yaml.Unmarshal([]byte(rec), &s); err != nil {
		t.Fatal(err)
	}
	o := s.KubernetesInventory.Objects
	if len(o) != 1 || o[0].Group != "batch" || o[0].Resource != "jobs" || o[0].Mode != "pull" || o[0].Interval != "60s" ||
		o[0].Namespaces[0] != "ml" || o[0].LabelSelector != "a" || o[0].Fields[0] != "status.active" || o[0].Labels[0] != "l" ||
		o[0].Lists[0].Path != "metadata.ownerReferences" || o[0].Lists[0].Fields[0] != "uid" || o[0].Lists[0].Max != 4 {
		t.Errorf("decoded %+v", o)
	}
}

// The training projection run by the pinned collector image over sample
// watch envelopes (testdata/inventory_training_objects.jsonl): each object
// ships exactly its contract fields, a field declared for one resource
// never ships on another's row, and the planted secrets never ship.
func TestClusterCollectorProjectsTrainingObjectsInTheCollector(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the pinned collector image in docker; runs in task test")
	}
	s := trainingInventorySpec()
	cfgYAML, err := s.ClusterCollectorConfig(*s.KubernetesInventory)
	if err != nil {
		t.Fatal(err)
	}
	doc := parseCollector(t, cfgYAML)
	sample, err := os.ReadFile(filepath.Join("testdata", "inventory_training_objects.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in, "objects.log"), sample, 0o644); err != nil {
		t.Fatal(err)
	}
	// filelog stands in for k8sobjects: each line is {"res", "body"}; res
	// becomes k8sobjects' k8s.resource.name attribute and body the body.
	cfg := collectorDoc{Receivers: map[string]map[string]any{"filelog": {
		"include": []string{"/in/*.log"},
		"operators": []any{
			map[string]any{"type": "json_parser", "parse_to": "attributes"},
			map[string]any{"type": "move", "from": "attributes.body", "to": "body"},
			map[string]any{"type": "move", "from": "attributes.res", "to": `attributes["k8s.resource.name"]`},
		},
	}}}
	raw, logs := runCollectorFile(t, cfg, map[string]any{inventoryProcessor: doc.Processors[inventoryProcessor]}, []string{inventoryProcessor}, in, "/in", "trainer-node-0-0")
	lines := strings.Count(strings.TrimSpace(string(sample)), "\n") + 1
	if n := strings.Count(raw, `"observedTimeUnixNano"`); n != lines {
		t.Fatalf("collector exported %d records, want %d:\n%s\ncollector logs:\n%s", n, lines, raw, logs)
	}
	bodies := exportedBodies(t, raw)
	wantPath := filepath.Join("testdata", "inventory_training_objects.projected.json")
	got, _ := json.MarshalIndent(bodies, "", "  ")
	got = append(got, '\n')
	if *updateGolden {
		if err := os.WriteFile(wantPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("%v (regenerate with -update)", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s differs from the collector's projection (-update to accept):\n%s", wantPath, got)
	}
	for _, secret := range []string{"ENV-VALUE-SECRET", "ARG-SECRET", "COMMAND-SECRET", "ANNOTATION-SECRET", "CONDITION-MESSAGE-SECRET", "TERMINATED-MESSAGE-SECRET", "LABEL-SECRET"} {
		if strings.Contains(raw, secret) {
			t.Errorf("exported %s", secret)
		}
	}
}

// exportedBodies decodes the file exporter's OTLP JSON into each record's
// k8s.resource.name and body, as plain JSON.
func exportedBodies(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		var doc struct {
			ResourceLogs []struct {
				ScopeLogs []struct {
					LogRecords []struct {
						Attributes []struct {
							Key   string         `json:"key"`
							Value map[string]any `json:"value"`
						} `json:"attributes"`
						Body map[string]any `json:"body"`
					} `json:"logRecords"`
				} `json:"scopeLogs"`
			} `json:"resourceLogs"`
		}
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatal(err)
		}
		for _, rl := range doc.ResourceLogs {
			for _, sl := range rl.ScopeLogs {
				for _, r := range sl.LogRecords {
					res := ""
					for _, a := range r.Attributes {
						if a.Key == "k8s.resource.name" {
							res, _ = a.Value["stringValue"].(string)
						}
					}
					out = append(out, map[string]any{"resource": res, "body": otlpValue(r.Body)})
				}
			}
		}
	}
	return out
}

// otlpValue turns an OTLP AnyValue into plain JSON.
func otlpValue(v map[string]any) any {
	switch {
	case v["stringValue"] != nil:
		return v["stringValue"]
	case v["boolValue"] != nil:
		return v["boolValue"]
	case v["intValue"] != nil:
		return v["intValue"]
	case v["doubleValue"] != nil:
		return v["doubleValue"]
	case v["kvlistValue"] != nil:
		m := map[string]any{}
		vals, _ := v["kvlistValue"].(map[string]any)["values"].([]any)
		for _, e := range vals {
			kv := e.(map[string]any)
			val, _ := kv["value"].(map[string]any)
			m[kv["key"].(string)] = otlpValue(val)
		}
		return m
	case v["arrayValue"] != nil:
		var l []any
		vals, _ := v["arrayValue"].(map[string]any)["values"].([]any)
		for _, e := range vals {
			val, _ := e.(map[string]any)
			l = append(l, otlpValue(val))
		}
		return l
	}
	return nil
}

// sanitizeObjects declare what validation refuses (a container's statuses,
// state and termination state, a CronJob's job template) and a CRD map
// holding forbidden keys deep inside a list, so the projection alone is
// what keeps the planted secrets out.
func sanitizeObjects() []InventoryObject {
	return []InventoryObject{
		{Resource: "pods", Mode: "watch",
			Fields: []string{"status.phase", "status.containerStatuses"},
			Lists:  []InventoryList{{Path: "status.containerStatuses", Fields: []string{"name", "ports", "state", "lastState.terminated"}, Max: 2}}},
		{Group: "batch", Resource: "cronjobs", Mode: "pull", Interval: "300s", Fields: []string{"spec.schedule", "spec.jobTemplate"}},
		{Group: "acme.dev", Resource: "widgets", Mode: "watch", Fields: []string{"status.report"}},
		{Group: "acme.dev", Resource: "gadgets", Mode: "watch"},
		{Group: "acme.dev", Resource: "envelopes", Mode: "pull", Interval: "60s"},
		{Group: "acme.dev", Resource: "badwatches", Mode: "watch"},
	}
}

// Validation refuses each of sanitizeObjects' composite declarations.
func TestInventoryObjectsRefuseCompositesHoldingSecrets(t *testing.T) {
	for _, tc := range []struct {
		o    InventoryObject
		want string
	}{
		{InventoryObject{Resource: "pods", Mode: "watch", Fields: []string{"status.containerStatuses"}}, `"containerStatuses" whole`},
		{InventoryObject{Resource: "pods", Mode: "watch", Lists: []InventoryList{{Path: "status.containerStatuses", Fields: []string{"state.terminated"}, Max: 1}}}, `"terminated" whole`},
		{InventoryObject{Resource: "pods", Mode: "watch", Lists: []InventoryList{{Path: "status.containerStatuses", Fields: []string{"state"}, Max: 1}}}, `"state" whole`},
		{InventoryObject{Group: "batch", Resource: "cronjobs", Mode: "watch", Fields: []string{"spec.jobTemplate"}}, `"jobTemplate" whole`},
	} {
		if err := tc.o.validate(nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: err = %v, want one naming %s", tc.o, err, tc.want)
		}
	}
}

// Every value a declared field copies is flattened and stripped of the
// forbidden keys, and a declared field never copies a list.
func TestInventoryStatementsSanitizeDeclaredValues(t *testing.T) {
	// The global-projection fixture is accepted without any declared fields.
	if err := sanitizeObjects()[3].validate(nil); err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, st := range inventoryStatements(sanitizeObjects()) {
		all = append(all, st.(string))
	}
	joined := strings.Join(all, "\n")
	for _, target := range []string{
		`log.cache["out"]["status"]["containerStatuses"]`, `log.cache["out"]["spec"]["jobTemplate"]`, `log.cache["out"]["status"]["report"]`,
		`log.cache["obj0_list0_0"]["state"]`, `log.cache["obj0_list0_1"]["lastState"]["terminated"]`,
		`log.cache["out"]["status"]["capacity"]`, `log.cache["obj3_global1_0"]["reason"]`,
		`log.cache["obj3_global1_0"]["status"]`, `log.cache["obj3_global0_0"]["name"]`, `log.cache["obj3_global0_0"]["image"]`,
	} {
		for _, want := range []string{"flatten(" + target + ") where IsMap(", "delete_matching_keys(" + target + ", "} {
			if !strings.Contains(joined, want) {
				t.Errorf("no statement %s...", want)
			}
		}
	}
	if !strings.Contains(joined, `set(log.cache["out"]["spec"]["jobTemplate"], log.cache["obj"]["spec"]["jobTemplate"]) where log.cache["obj"]["spec"]["jobTemplate"] != nil and not IsList(`) {
		t.Error("a declared field's copy is not guarded against a list")
	}
	if !strings.Contains(joined, `set(log.cache["obj0_list0_0"]["ports"], log.cache["obj"]["status"]["containerStatuses"][0]["ports"]) where log.cache["obj"]["status"]["containerStatuses"][0]["ports"] != nil and not IsList(`) {
		t.Error("a declared list field holding a list is not dropped")
	}
	// A path through a forbidden segment copies nothing, validated or not.
	for _, st := range inventoryStatements([]InventoryObject{{Resource: "pods", Mode: "watch", Fields: []string{"status.message"},
		Lists: []InventoryList{{Path: "spec.containers.env", Fields: []string{"value"}, Max: 1}, {Path: "spec.containers", Fields: []string{"args"}, Max: 1}}}}) {
		if s := st.(string); strings.Contains(s, `"message"]`) || strings.Contains(s, `"env"]`) || strings.Contains(s, `"args"]`) {
			t.Errorf("statement copies through a forbidden segment: %s", s)
		}
	}
	re := regexp.MustCompile(inventoryForbiddenKeyRE)
	for key, want := range map[string]bool{
		"message": true, "terminated.message": true, "spec.template.spec.containers.0.env.0.value": true,
		"steps.0.data.token": true, "summary.note": true, "a.envFrom": true,
		"terminated.reason": false, "nvidia.com/gpu": false, "messages": false, "spec.template.spec.containers.0.image": false,
	} {
		if re.MatchString(key) != want {
			t.Errorf("forbidden-key match of %q = %v, want %v", key, !want, want)
		}
	}
}

// The projection, run by the pinned collector image over declarations
// validation would refuse: no planted secret ships, while the safe leaves
// beside them do (a map flattened to dotted keys).
func TestClusterCollectorSanitizesDeclaredValuesInTheCollector(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the pinned collector image in docker; runs in task test")
	}
	sample, err := os.ReadFile(filepath.Join("testdata", "inventory_sanitize_objects.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in, "objects.log"), sample, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := collectorDoc{Receivers: map[string]map[string]any{"filelog": {
		"include": []string{"/in/*.log"},
		"operators": []any{
			map[string]any{"type": "json_parser", "parse_to": "attributes"},
			map[string]any{"type": "move", "from": "attributes.body", "to": "body"},
			map[string]any{"type": "move", "from": "attributes.res", "to": `attributes["k8s.resource.name"]`},
		},
	}}}
	proc := map[string]any{
		"error_mode":     "silent",
		"log_statements": []any{map[string]any{"context": "log", "statements": inventoryStatements(sanitizeObjects())}},
	}
	raw, logs := runCollectorFile(t, cfg, map[string]any{inventoryProcessor: proc}, []string{inventoryProcessor}, in, "/in", "gadget-last")
	if n := strings.Count(raw, `"observedTimeUnixNano"`); n != 8 {
		t.Fatalf("collector exported %d records, want 8:\n%s\ncollector logs:\n%s", n, raw, logs)
	}
	for _, secret := range []string{"TERMINATED-MESSAGE-SECRET", "LAST-TERMINATED-MESSAGE-SECRET", "LIST-FIELD-MESSAGE-SECRET", "ANNOTATION-SECRET",
		"COMMAND-SECRET", "ARG-SECRET", "ENV-VALUE-SECRET", "ENVFROM-SECRET", "NOTE-SECRET", "STEP-MESSAGE-SECRET", "DATA-SECRET",
		"GLOBAL-ENV-SECRET", "GLOBAL-MESSAGE-SECRET", "GLOBAL-DATA-SECRET", "GLOBAL-STATUS-SECRET", "GLOBAL-REASON-SECRET", "GLOBAL-NAME-SECRET", "GLOBAL-IMAGE-SECRET",
		"PULL-TYPE-SECRET", "WATCH-TYPE-SECRET", "INVALID-WATCH-TYPE-SECRET"} {
		if strings.Contains(raw, secret) {
			t.Errorf("exported %s", secret)
		}
	}
	got := map[string]string{}
	for _, b := range exportedBodies(t, raw) {
		j, _ := json.Marshal(b["body"])
		res := b["resource"].(string)
		if res == "envelopes" {
			body := b["body"].(map[string]any)
			if body["type"] != nil || body["object"] != nil || body["kind"] != "Envelope" {
				t.Errorf("pull CRD was treated as an envelope: %s", j)
			}
			name := body["metadata"].(map[string]any)["name"]
			if name != "pull-envelope" && name != "pull-scalar" {
				t.Errorf("pull CRD lost its metadata: %s", j)
			}
		}
		got[res] = string(j)
	}
	for res, wants := range map[string][]string{
		"pods": {`"phase":"Failed"`, `"containerStatuses":[{`, `"name":"node"`, `"terminated.reason":"OOMKilled"`,
			`"lastState":{"terminated":{"exitCode":1,"finishedAt":"2026-11-20T09:59:00Z","reason":"Error"}}`},
		"cronjobs": {`"schedule":"0 3 * * *"`, `"spec.backoffLimit":2`, `"spec.template.spec.containers.0.image":"ghcr.io/acme/eval:1.0"`},
		"widgets":  {`"report":{"steps.0.name":"fetch","summary.ok":true}`},
		"gadgets": {`"capacity":{"cpu":"4"}`, `"reason":{"code":"Healthy"}`, `"status":{"value":"True"}`,
			`"name":{"value":"worker"}`, `"image":{"ref":"acme/worker:v1"}`},
	} {
		for _, want := range wants {
			if !strings.Contains(got[res], want) {
				t.Errorf("%s row %s lacks %s", res, got[res], want)
			}
		}
	}
	// The pod's containerStatuses field (a list) and its ports list field
	// never ship: the only containerStatuses is the declared list's.
	if strings.Contains(got["pods"], `"ports"`) || strings.Count(got["pods"], `"containerStatuses"`) != 1 {
		t.Errorf("pods row copies a list as a field: %s", got["pods"])
	}
}
