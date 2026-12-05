package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The cluster collector (kcl/schema.k KubernetesInventory): one collector
// per cluster that opts in, beside the node agent and exporting to the same
// destination with the same credential. Where the node agent collects what
// each node sees (pods' telemetry, kubelet stats, logs), this one reads the
// cluster's own objects through the API server: Nodes, DaemonSets and
// Deployments, and Events. It is a single replica, because k8sobjects read
// by two would ship every row twice.
//
// Every row it ships is a log record carrying the resource attribute
// ClusterNameAttribute (the agent's cluster, its kube context), k8sobjects'
// own `k8s.resource.name` attribute ("nodes", "daemonsets", "deployments",
// "events") and, as its body, the object projected onto inventoryFields (an
// Event: the watch envelope, `{type, object}`, with the object projected).
// It sets no service.name.
const (
	// ClusterCollectorName names the cluster collector's Deployment,
	// ConfigMap and ServiceAccount; its ClusterRole and binding are
	// "<namespace>-cluster-collector".
	ClusterCollectorName = "cluster-collector"
	// ClusterNameAttribute is the resource attribute naming the cluster
	// (its kube context) on the cluster collector's rows and, with
	// KubernetesInventory, on the node agent's scrapes.
	ClusterNameAttribute = "k8s.cluster.name"
	// NodeNameAttribute is the resource attribute naming the node on the
	// node agent's scrapes, with KubernetesInventory.
	NodeNameAttribute = "k8s.node.name"
	// scrapeClusterProcessor is the node agent's processor stamping the
	// cluster and node on its scrape pipelines.
	scrapeClusterProcessor    = "resource/k8s_cluster"
	clusterCollectorMemoryMiB = 256
	// inventoryProcessor projects each object onto inventoryFields.
	inventoryProcessor = "transform/inventory_allowlist"
	// clusterCollectorConfigAnnotation is the pod-template annotation
	// holding the SHA-256 of the collector's config, so a config change
	// rolls the pod: the collector reads its config only at startup.
	clusterCollectorConfigAnnotation = "forge.dev/config-sha256"
)

// inventoryFields are the only object fields the cluster collector ships,
// as paths into the object. A whole Deployment or DaemonSet carries what
// must never reach telemetry: literal credentials in container env values
// and args, and the last-applied-configuration annotation copying them. So
// the body is wiped and rebuilt from this allowlist, and a field a new
// Kubernetes release adds, an annotation, an env value or a status message
// is dropped because it is not named here. A map copied whole holds only
// resource quantities (a Node's capacity and allocatable).
var inventoryFields = [][]string{
	{"kind"}, {"apiVersion"},
	{"metadata", "name"}, {"metadata", "namespace"}, {"metadata", "uid"},
	{"metadata", "creationTimestamp"}, {"metadata", "deletionTimestamp"}, {"metadata", "generation"},
	// Nodes.
	{"spec", "unschedulable"}, {"spec", "providerID"},
	{"status", "capacity"}, {"status", "allocatable"},
	{"status", "nodeInfo", "architecture"}, {"status", "nodeInfo", "operatingSystem"},
	{"status", "nodeInfo", "osImage"}, {"status", "nodeInfo", "kernelVersion"},
	{"status", "nodeInfo", "kubeletVersion"}, {"status", "nodeInfo", "containerRuntimeVersion"},
	// Deployments and DaemonSets.
	{"spec", "replicas"},
	{"status", "observedGeneration"}, {"status", "replicas"}, {"status", "readyReplicas"},
	{"status", "availableReplicas"}, {"status", "updatedReplicas"}, {"status", "unavailableReplicas"},
	{"status", "desiredNumberScheduled"}, {"status", "currentNumberScheduled"}, {"status", "numberReady"},
	{"status", "numberAvailable"}, {"status", "numberUnavailable"}, {"status", "numberMisscheduled"},
	{"status", "updatedNumberScheduled"},
	// events.k8s.io Events. Not `note`: free text a controller writes.
	{"type"}, {"reason"}, {"action"}, {"reportingController"}, {"eventTime"},
	{"deprecatedCount"}, {"deprecatedFirstTimestamp"}, {"deprecatedLastTimestamp"},
	{"series", "count"}, {"series", "lastObservedTime"},
	{"regarding", "apiVersion"}, {"regarding", "kind"}, {"regarding", "namespace"},
	{"regarding", "name"}, {"regarding", "uid"},
}

// inventoryLabels are the metadata.labels keys shipped: the ones naming
// what a component is and who installed it. Any other label is dropped.
var inventoryLabels = []string{
	"app.kubernetes.io/name", "app.kubernetes.io/instance", "app.kubernetes.io/version",
	"app.kubernetes.io/component", "app.kubernetes.io/part-of", "app.kubernetes.io/managed-by",
	"helm.sh/chart", "forge.dev/component-owner",
}

// inventoryLists are the lists shipped, each element projected onto its
// fields and the list cut at max elements (OTTL has no loop, so each
// element is copied by index).
var inventoryLists = []struct {
	path   []string
	fields []string
	max    int
}{
	{[]string{"spec", "template", "spec", "containers"}, []string{"name", "image"}, 8},
	{[]string{"status", "conditions"}, []string{"type", "status", "reason", "lastTransitionTime"}, 16},
}

// builtinInventoryResources are the resources the cluster collector always
// reads (events only with KubernetesInventory.Events); an InventoryObject
// may not declare one again, or its rows would ship twice.
var builtinInventoryResources = map[string]bool{"nodes": true, "daemonsets": true, "deployments": true, "events": true}

// inventoryForbiddenSegments are object keys whose values carry
// credentials or free text: a declared field or list path through one is
// refused, wherever it sits.
var inventoryForbiddenSegments = map[string]bool{
	"env": true, "envFrom": true, "args": true, "command": true, "annotations": true,
	"message": true, "note": true, "managedFields": true, "data": true, "stringData": true, "binaryData": true,
}

// inventoryForbiddenLeaves are keys whose whole value holds a pod template,
// container specs or one of the forbidden keys: a declared field may name
// a leaf under one, never copy it whole (a declared list path may end in
// one: only its named fields ship).
var inventoryForbiddenLeaves = map[string]bool{
	"metadata": true, "spec": true, "status": true, "template": true, "labels": true,
	"containers": true, "initContainers": true, "ephemeralContainers": true, "volumes": true,
	"podSets": true, "replicatedJobs": true, "trainer": true, "initializer": true,
	"podTemplateOverrides": true, "podSpecOverrides": true, "conditions": true, "ownerReferences": true,
	"jobTemplate": true, "containerStatuses": true, "initContainerStatuses": true, "ephemeralContainerStatuses": true,
	"state": true, "lastState": true, "terminated": true, "waiting": true,
}

// inventoryForbiddenKeyRE matches a flattened key ("a.b.0.c") with a
// forbidden segment anywhere in it. Validation refuses only what a
// declaration names, and a CRD's field can hold anything, so a declared
// field whose value is a map is flattened and every key this matches
// deleted before it ships, however deep it sat (maps inside lists too).
var inventoryForbiddenKeyRE = func() string {
	keys := make([]string, 0, len(inventoryForbiddenSegments))
	for k := range inventoryForbiddenSegments {
		keys = append(keys, regexp.QuoteMeta(k))
	}
	sort.Strings(keys)
	return `(^|\.)(` + strings.Join(keys, "|") + `)(\.|$)`
}()

var inventorySegmentRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// inventoryPath splits a dotted field path ("status.admission.clusterQueue")
// and refuses one that would ship forbidden data. leaf is false for a
// declared list's own path, which may end in a container list.
func inventoryPath(p string, leaf bool) ([]string, error) {
	segs := strings.Split(p, ".")
	for _, s := range segs {
		if !inventorySegmentRE.MatchString(s) {
			return nil, fmt.Errorf("field path %q: segment %q is not an object key (dotted keys like status.phase)", p, s)
		}
		if inventoryForbiddenSegments[s] {
			return nil, fmt.Errorf("field path %q goes through %q, which carries credentials or free text and never ships; name the fields you need beside it", p, s)
		}
	}
	if last := segs[len(segs)-1]; leaf && inventoryForbiddenLeaves[last] {
		return nil, fmt.Errorf("field path %q copies %q whole, which can hold a pod template, env or messages; name its leaves (e.g. %s.<field>) or declare it under lists", p, last, p)
	}
	return segs, nil
}

// InventoryObject is one more resource the cluster collector reads, beyond
// the built-in Nodes, DaemonSets, Deployments and Events (kcl/schema.k
// InventoryObject). Its rows carry `k8s.resource.name` = Resource, and its
// Fields, Labels and Lists are projected onto those rows only, on top of
// the global allowlist.
type InventoryObject struct {
	// Group is the API group, "" for the core group.
	Group    string `json:"group"`
	Resource string `json:"resource"`
	// Mode is "watch" (every transition and deletion, inside the envelope
	// `{type, object}`) or "pull" (a list every Interval).
	Mode     string `json:"mode"`
	Interval string `json:"interval,omitempty"`
	// Namespaces limits the read; empty reads every namespace.
	Namespaces    []string `json:"namespaces,omitempty"`
	LabelSelector string   `json:"labelSelector,omitempty"`
	// Fields are dotted paths ("spec.queueName") copied when present. A
	// map named whole ships flattened to dotted keys, any key through a
	// forbidden segment dropped (a quantity map ships unchanged); a list
	// never ships as a field, only declared under Lists.
	Fields []string `json:"fields,omitempty"`
	// Labels are metadata.labels keys shipped beside the global ones.
	Labels []string        `json:"labels,omitempty"`
	Lists  []InventoryList `json:"lists,omitempty"`
}

// InventoryList is a list of maps shipped element by element: each of the
// first Max elements projected onto Fields (dotted paths into the element,
// "state.terminated.reason"), each copied as an InventoryObject field is.
type InventoryList struct {
	Path   string   `json:"path"`
	Fields []string `json:"fields"`
	Max    int      `json:"max"`
}

const inventoryListMaxCap = 64

func (o InventoryObject) validate(globalLists map[string]bool) error {
	name := o.Group + "/" + o.Resource
	if o.Resource == "" {
		return fmt.Errorf("kubernetes inventory object (group %q): resource is required (the plural, e.g. pods)", o.Group)
	}
	if builtinInventoryResources[o.Resource] {
		return fmt.Errorf("kubernetes inventory object %s: %s is already collected; remove it from objects", name, o.Resource)
	}
	switch o.Mode {
	case "watch":
	case "pull":
		if !durationRE.MatchString(o.Interval) {
			return fmt.Errorf("kubernetes inventory object %s: pull interval %q is not a duration like 300s", name, o.Interval)
		}
	default:
		return fmt.Errorf("kubernetes inventory object %s: mode %q must be watch or pull", name, o.Mode)
	}
	for _, f := range o.Fields {
		if _, err := inventoryPath(f, true); err != nil {
			return fmt.Errorf("kubernetes inventory object %s: %w", name, err)
		}
	}
	for _, l := range o.Labels {
		if l == "" {
			return fmt.Errorf("kubernetes inventory object %s: an empty label key", name)
		}
	}
	for _, l := range o.Lists {
		if _, err := inventoryPath(l.Path, false); err != nil {
			return fmt.Errorf("kubernetes inventory object %s: list %w", name, err)
		}
		if globalLists[l.Path] {
			return fmt.Errorf("kubernetes inventory object %s: list %s is already shipped for every object; remove it", name, l.Path)
		}
		if l.Max < 1 || l.Max > inventoryListMaxCap {
			return fmt.Errorf("kubernetes inventory object %s: list %s max %d must be 1..%d", name, l.Path, l.Max, inventoryListMaxCap)
		}
		if len(l.Fields) == 0 {
			return fmt.Errorf("kubernetes inventory object %s: list %s names no fields", name, l.Path)
		}
		for _, f := range l.Fields {
			if _, err := inventoryPath(f, true); err != nil {
				return fmt.Errorf("kubernetes inventory object %s: list %s: %w", name, l.Path, err)
			}
		}
	}
	return nil
}

// ottlPath renders root followed by each key as an OTTL map index.
func ottlPath(root string, keys ...string) string {
	var b strings.Builder
	b.WriteString(root)
	for _, k := range keys {
		b.WriteString("[")
		b.WriteString(strconv.Quote(k))
		b.WriteString("]")
	}
	return b.String()
}

// inventoryStatements are the OTTL log statements projecting a k8sobjects
// body onto inventoryFields, inventoryLabels and inventoryLists. They wipe
// the body before copying anything back, so whatever fails afterwards (a
// type a path does not expect, an index past a list's end) leaves a field
// out, never the original body in. A pull body is the object; a watch body
// is the envelope `{type, object}`, whose type is kept and object projected.
//
// Each declared InventoryObject adds its own fields, labels and lists,
// applied only to rows whose `k8s.resource.name` attribute (k8sobjects')
// is that object's resource. objects must have been validated, but what
// a declared field copies is sanitized whatever was declared.
func inventoryStatements(objects []InventoryObject) []any {
	const raw, obj, out = `log.cache["raw"]`, `log.cache["obj"]`, `log.cache["out"]`
	// Only configured watch resources carry envelopes. A pull CRD can have
	// its own object and type fields; neither makes it a watch event.
	watchResources := []string{`log.attributes["k8s.resource.name"] == "events"`}
	for _, o := range objects {
		if o.Mode == "watch" {
			watchResources = append(watchResources, `log.attributes["k8s.resource.name"] == `+strconv.Quote(o.Resource))
		}
	}
	watch := "(" + strings.Join(watchResources, " or ") + ") and IsMap(" + raw + `["object"]) and IsString(` + raw + `["type"]) and IsMatch(` + raw + `["type"], "^(ADDED|MODIFIED|DELETED|BOOKMARK|ERROR)$")`
	watch = "(" + watch + ")"
	st := []string{
		"set(" + raw + ", log.body)",
		"set(log.body, {})",
		"set(" + obj + ", " + raw + `["object"]) where ` + watch,
		"set(" + obj + ", " + raw + ") where not " + watch,
	}
	and := func(cond string) string {
		if cond == "" {
			return ""
		}
		return " and " + cond
	}
	copyField := func(cond string, path ...string) {
		src := ottlPath(obj, path...)
		st = append(st, "set("+ottlPath(out, path...)+", "+src+") where "+src+" != nil"+and(cond))
	}
	// sanitize keeps a declared field's copied value inside the boundary
	// validation draws only around the paths a declaration names: a map
	// (a CRD's, or a known one such as a container's state) is flattened
	// to dotted keys and every key through a forbidden segment deleted,
	// however deep it sat, maps inside lists included. A flat map (a
	// quantity map) ships unchanged.
	sanitize := func(cond, target string) {
		st = append(st,
			"flatten("+target+") where IsMap("+target+")"+and(cond),
			"delete_matching_keys("+target+", "+strconv.Quote(inventoryForbiddenKeyRE)+") where IsMap("+target+")"+and(cond))
	}
	// copyDeclared copies a declared field: never a list (a list ships
	// element by element, declared under lists), and a map sanitized.
	copyDeclared := func(cond string, path ...string) {
		src := ottlPath(obj, path...)
		st = append(st, "set("+ottlPath(out, path...)+", "+src+") where "+src+" != nil and not IsList("+src+")"+and(cond))
		sanitize(cond, ottlPath(out, path...))
	}
	// copyList copies the first max elements of the list at path, each
	// projected onto fields: single keys in one map literal, nested paths
	// set one by one into the element. A declared list's fields are all
	// set one by one, each as copyDeclared copies a field (a list inside
	// the literal would fail it, and the element with it).
	copyList := func(cond, key string, path []string, fields [][]string, max int, declared bool) {
		list := ottlPath(obj, path...)
		var items []string
		where := ""
		if cond != "" {
			where = " where " + cond
		}
		for i := range max {
			item := fmt.Sprintf(`log.cache["%s_%d"]`, key, i)
			elem := list + "[" + strconv.Itoa(i) + "]"
			var kv []string
			var nested [][]string
			for _, f := range fields {
				if len(f) == 1 && !declared {
					kv = append(kv, strconv.Quote(f[0])+": "+elem+ottlPath("", f[0]))
				} else {
					nested = append(nested, f)
				}
			}
			st = append(st, "set("+item+", {"+strings.Join(kv, ", ")+"})"+where)
			for _, f := range nested {
				src, dst := ottlPath(elem, f...), ottlPath(item, f...)
				if !declared {
					st = append(st, "set("+dst+", "+src+") where "+src+" != nil"+and(cond))
					continue
				}
				st = append(st, "set("+dst+", "+src+") where "+src+" != nil and not IsList("+src+")"+and(cond))
				sanitize(cond, dst)
			}
			items = append(items, item)
			cmp := "=="
			if i == max-1 {
				cmp = ">="
			}
			st = append(st, "set("+ottlPath(out, path...)+", ["+strings.Join(items, ", ")+"]) where Len("+list+") "+cmp+" "+strconv.Itoa(i+1)+and(cond))
		}
	}
	// Only built-in schemas guarantee the global fields' value types.
	// Extra resources use the sanitized path even for the global projection.
	var builtinConditions []string
	for _, o := range objects {
		builtinConditions = append(builtinConditions, `log.attributes["k8s.resource.name"] != `+strconv.Quote(o.Resource))
	}
	builtinCond := strings.Join(builtinConditions, " and ")
	for _, f := range inventoryFields {
		copyField(builtinCond, f...)
	}
	for _, l := range inventoryLabels {
		copyField(builtinCond, "metadata", "labels", l)
	}
	for li, l := range inventoryLists {
		fields := make([][]string, len(l.fields))
		for i, f := range l.fields {
			fields[i] = []string{f}
		}
		copyList(builtinCond, fmt.Sprintf("list%d", li), l.path, fields, l.max, false)
	}
	// The statements never depend on validation for what they copy: a
	// path through a forbidden segment is skipped (validation refuses it
	// with the reason), and sanitize strips what a copied value holds.
	split := func(p string) ([]string, bool) {
		segs := strings.Split(p, ".")
		for _, s := range segs {
			if inventoryForbiddenSegments[s] {
				return nil, false
			}
		}
		return segs, true
	}
	for oi, o := range objects {
		cond := `log.attributes["k8s.resource.name"] == ` + strconv.Quote(o.Resource)
		for _, f := range inventoryFields {
			// Top-level type describes built-in Events, not arbitrary CRDs
			// or malformed watch envelopes.
			if len(f) == 1 && f[0] == "type" {
				continue
			}
			copyDeclared(cond, f...)
		}
		for _, l := range inventoryLabels {
			copyDeclared(cond, "metadata", "labels", l)
		}
		for li, l := range inventoryLists {
			fields := make([][]string, len(l.fields))
			for i, f := range l.fields {
				fields[i] = []string{f}
			}
			copyList(cond, fmt.Sprintf("obj%d_global%d", oi, li), l.path, fields, l.max, true)
		}
		for _, f := range o.Fields {
			if p, ok := split(f); ok {
				copyDeclared(cond, p...)
			}
		}
		for _, l := range o.Labels {
			copyDeclared(cond, "metadata", "labels", l)
		}
		for li, l := range o.Lists {
			path, ok := split(l.Path)
			if !ok {
				continue
			}
			var fields [][]string
			for _, f := range l.Fields {
				if p, ok := split(f); ok {
					fields = append(fields, p)
				}
			}
			if len(fields) > 0 {
				copyList(cond, fmt.Sprintf("obj%d_list%d", oi, li), path, fields, l.Max, true)
			}
		}
	}
	st = append(st,
		`set(log.body["type"], `+raw+`["type"]) where `+watch,
		`set(log.body["object"], `+out+") where "+watch,
		"set(log.body, "+out+") where not "+watch,
	)
	return strs(st...)
}

// KubernetesInventory is what a cluster's ObservabilityAgent record asks
// for when the env opts in (kcl/schema.k KubernetesInventory). Nil renders
// none.
type KubernetesInventory struct {
	// Cluster is the agent's cluster (its kube context), stamped as
	// ClusterNameAttribute.
	Cluster string `json:"cluster"`
	// NodeInterval is how often Nodes are listed; WorkloadInterval how
	// often DaemonSets and Deployments are. Collector durations ("60s").
	NodeInterval     string `json:"nodeInterval"`
	WorkloadInterval string `json:"workloadInterval"`
	// Events watches events.k8s.io Events.
	Events bool `json:"events"`
	// Objects are further resources to read, each with the fields shipped
	// for it. Empty renders exactly the built-in inventory.
	Objects []InventoryObject `json:"objects,omitempty"`
}

var durationRE = regexp.MustCompile(`^[0-9]+(ms|s|m|h)$`)

func (c KubernetesInventory) validate() error {
	if c.Cluster == "" {
		return fmt.Errorf("kubernetes inventory: cluster is required")
	}
	for field, v := range map[string]string{"nodeInterval": c.NodeInterval, "workloadInterval": c.WorkloadInterval} {
		if !durationRE.MatchString(v) {
			return fmt.Errorf("kubernetes inventory: %s %q is not a duration like 60s", field, v)
		}
	}
	globalLists := map[string]bool{}
	for _, l := range inventoryLists {
		globalLists[strings.Join(l.path, ".")] = true
	}
	seen := map[string]bool{}
	for _, o := range c.Objects {
		// k8s.resource.name is the plural alone, so two groups' same
		// plural would share one row stream and one projection.
		if seen[o.Resource] {
			return fmt.Errorf("kubernetes inventory: resource %q is declared twice in objects", o.Resource)
		}
		seen[o.Resource] = true
		if err := o.validate(globalLists); err != nil {
			return err
		}
	}
	return nil
}

// ClusterCollectorConfig is the cluster collector's configuration, as YAML.
func (s ObservabilityAgentSpec) ClusterCollectorConfig(c KubernetesInventory) (string, error) {
	if err := s.validate(); err != nil {
		return "", err
	}
	if err := c.validate(); err != nil {
		return "", err
	}
	objects := []any{
		map[string]any{"name": "nodes", "mode": "pull", "interval": c.NodeInterval},
		map[string]any{"name": "daemonsets", "group": "apps", "mode": "pull", "interval": c.WorkloadInterval},
		map[string]any{"name": "deployments", "group": "apps", "mode": "pull", "interval": c.WorkloadInterval},
	}
	if c.Events {
		objects = append(objects, map[string]any{"name": "events", "group": "events.k8s.io", "mode": "watch"})
	}
	for _, o := range c.Objects {
		m := map[string]any{"name": o.Resource, "mode": o.Mode}
		if o.Group != "" {
			m["group"] = o.Group
		}
		if o.Mode == "pull" {
			m["interval"] = o.Interval
		}
		if len(o.Namespaces) > 0 {
			m["namespaces"] = strs(o.Namespaces...)
		}
		if o.LabelSelector != "" {
			m["label_selector"] = o.LabelSelector
		}
		objects = append(objects, m)
	}
	// No persistent queue: a Deployment has no host directory to keep one
	// in, and a pull re-reads the whole inventory on its next interval.
	exp := s.exporter()
	delete(exp["sending_queue"].(map[string]any), "storage")
	extensions := map[string]any{"health_check": map[string]any{"endpoint": "0.0.0.0:13133"}}
	extNames := []string{"health_check"}
	if s.TokenSecret != nil {
		extensions[bearerAuthName] = bearerExtension()
		extNames = append(extNames, bearerAuthName)
	}
	limit := clusterCollectorMemoryMiB
	cfg := map[string]any{
		"extensions": extensions,
		"receivers": map[string]any{
			"k8sobjects": map[string]any{"auth_type": "serviceAccount", "objects": objects},
		},
		"processors": map[string]any{
			"memory_limiter": map[string]any{"check_interval": "1s", "limit_mib": limit * 80 / 100, "spike_limit_mib": limit * 20 / 100},
			// error_mode silent: a statement that fails on one object (a
			// list shorter than an index it copies) only leaves that field
			// out, and the body was wiped first (inventoryStatements).
			inventoryProcessor: map[string]any{
				"error_mode":     "silent",
				"log_statements": []any{map[string]any{"context": "log", "statements": inventoryStatements(c.Objects)}},
			},
			"resource": map[string]any{"attributes": []any{
				map[string]any{"key": ClusterNameAttribute, "value": c.Cluster, "action": "upsert"},
			}},
			"batch": map[string]any{},
		},
		"exporters": map[string]any{s.exporterName(): exp},
		"service": map[string]any{
			"extensions": strs(extNames...),
			"pipelines": map[string]any{
				"logs": map[string]any{
					"receivers":  strs("k8sobjects"),
					"processors": strs("memory_limiter", inventoryProcessor, "resource", "batch"),
					"exporters":  strs(s.exporterName()),
				},
			},
		},
	}
	return marshalConfig(cfg)
}

// stampScrapeCluster adds ClusterNameAttribute and NodeNameAttribute to
// each of the node agent's declared-telemetry scrape pipelines
// (`metrics/telemetry_<service>`), before its batch processor, when the
// agent's cluster opts in to its Kubernetes inventory, so a scraped row
// joins the inventory's Nodes. Other pipelines are untouched.
func (s ObservabilityAgentSpec) stampScrapeCluster(cfg map[string]any) {
	if s.KubernetesInventory == nil {
		return
	}
	pipelines, _ := cfg["service"].(map[string]any)["pipelines"].(map[string]any)
	processors, _ := cfg["processors"].(map[string]any)
	stamped := false
	for _, t := range s.declaredTelemetry() {
		p, ok := pipelines["metrics/telemetry_"+t.ServiceName].(map[string]any)
		if !ok {
			continue
		}
		stamped = true
		var out []any
		inserted := false
		for _, v := range p["processors"].([]any) {
			if v == "batch" && !inserted {
				out = append(out, scrapeClusterProcessor)
				inserted = true
			}
			out = append(out, v)
		}
		if !inserted {
			out = append(out, scrapeClusterProcessor)
		}
		p["processors"] = out
	}
	if stamped {
		// The agent pulls only its own node's pods (DiscoverNodePods; an
		// address it would pull from every node is refused), so every
		// scraped row's pod runs on K8S_NODE_NAME. A scrape row otherwise
		// carries no k8s.node.name, and an exporter's own host label is
		// often not a node name.
		processors[scrapeClusterProcessor] = map[string]any{"attributes": []any{
			map[string]any{"key": ClusterNameAttribute, "value": s.KubernetesInventory.Cluster, "action": "upsert"},
			map[string]any{"key": NodeNameAttribute, "value": "${env:K8S_NODE_NAME}", "action": "upsert"},
		}}
	}
}

// renderClusterCollector renders the cluster collector's ServiceAccount,
// read-only ClusterRole + binding, ConfigMap and one-replica Deployment.
func renderClusterCollector(s ObservabilityAgentSpec, c KubernetesInventory, ctx ObservabilityContext) ([]runtime.Object, error) {
	cfg, err := s.ClusterCollectorConfig(c)
	if err != nil {
		return nil, fmt.Errorf("cluster collector: %w", err)
	}
	// The collector reads its config once, at startup, and a ConfigMap
	// edit restarts nothing: the digest in the pod template is what rolls
	// the pod when the config changes (events turned off, an interval).
	sum := sha256.Sum256([]byte(cfg))
	digest := hex.EncodeToString(sum[:])
	name, ns := ClusterCollectorName, ctx.Namespace
	labels := managedLabels(name, ctx.PartOf)
	selector := map[string]string{LabelName: name}
	read := []string{"get", "list", "watch"}
	sa := &corev1.ServiceAccount{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"}, ObjectMeta: objectMeta(name, ns, labels)}
	// Read-only, and only what the receiver lists: no Secrets, no
	// nodes/proxy, no write verb, and no Events unless it watches them.
	rules := []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: read},
		{APIGroups: []string{"apps"}, Resources: []string{"daemonsets", "deployments"}, Verbs: read},
	}
	if c.Events {
		rules = append(rules, rbacv1.PolicyRule{APIGroups: []string{"events.k8s.io"}, Resources: []string{"events"}, Verbs: read})
	}
	// Exactly each declared object, read-only.
	for _, o := range c.Objects {
		rules = append(rules, rbacv1.PolicyRule{APIGroups: []string{o.Group}, Resources: []string{o.Resource}, Verbs: read})
	}
	role := &rbacv1.ClusterRole{
		TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
		ObjectMeta: objectMeta(ns+"-"+name, "", labels),
		Rules:      rules,
	}
	binding := &rbacv1.ClusterRoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
		ObjectMeta: objectMeta(ns+"-"+name, "", labels),
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: ns + "-" + name},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: ns}},
	}
	cm := &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: objectMeta(name, ns, labels),
		Data:       map[string]string{"config.yaml": cfg},
	}
	limit := clusterCollectorMemoryMiB
	env := []corev1.EnvVar{{Name: "GOMEMLIMIT", Value: strconv.Itoa(limit*80/100) + "MiB"}}
	if s.HeadersSecret != nil {
		env = append(env, corev1.EnvVar{Name: agentHeadersEnv, ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: s.HeadersSecret.Name}, Key: s.HeadersSecret.Key},
		}})
	}
	volumes := []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}}
	mounts := []corev1.VolumeMount{{Name: "config", MountPath: "/etc/otel", ReadOnly: true}}
	if s.TokenSecret != nil {
		// The node agent's token Secret, mounted the same way (a whole
		// directory, optional) so a renewal reaches it with no restart.
		optional := true
		volumes = append(volumes, corev1.Volume{Name: "otlp-token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: s.TokenSecret.Name,
			Optional:   &optional,
			Items:      []corev1.KeyToPath{{Key: s.TokenSecret.Key, Path: agentTokenFile}},
		}}})
		mounts = append(mounts, corev1.VolumeMount{Name: "otlp-token", MountPath: agentTokenDir, ReadOnly: true})
	}
	replicas, nonRoot, noEscalate, readOnly, uid := int32(1), true, false, true, int64(10001)
	probe := corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(13133)}}
	dep := &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: objectMeta(name, ns, labels),
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			// Never two at once: both would ship the same inventory.
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: copyLabels(labels), Annotations: map[string]string{clusterCollectorConfigAnnotation: digest}},
				Spec: corev1.PodSpec{
					ServiceAccountName: name,
					EnableServiceLinks: new(false),
					Containers: []corev1.Container{{
						Name:           "collector",
						Image:          s.Image,
						Args:           []string{"--config=/etc/otel/config.yaml"},
						Env:            env,
						Ports:          []corev1.ContainerPort{{Name: "health", ContainerPort: 13133, Protocol: corev1.ProtocolTCP}},
						ReadinessProbe: &corev1.Probe{ProbeHandler: probe},
						LivenessProbe:  &corev1.Probe{ProbeHandler: probe, InitialDelaySeconds: 10},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("20m"), corev1.ResourceMemory: resource.MustParse(strconv.Itoa(limit/2) + "Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(strconv.Itoa(limit) + "Mi")},
						},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:             &nonRoot,
							RunAsUser:                &uid,
							AllowPrivilegeEscalation: &noEscalate,
							ReadOnlyRootFilesystem:   &readOnly,
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
							SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
						},
						VolumeMounts: mounts,
					}},
					Volumes: volumes,
				},
			},
		},
	}
	return []runtime.Object{sa, role, binding, cm, dep}, nil
}
