package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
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
	// A forge.Spares placeholder (kcl/ml.k): its accelerators are held idle
	// on purpose, and control-plane's accel-idle skips what carries it.
	"forge.dev/spare",
}

// inventoryNodeLabels are the metadata.labels keys a Node ships beside
// inventoryLabels: what an accelerator fleet is read from (control-plane's
// mlfleet, `forge ml discover`). A Node's labels are written by the kubelet,
// the cloud's node controller and the accelerator vendors' feature
// discovery, and describe the machine: its pool, capacity type, instance
// type, zone and accelerators. None is a credential, but a cluster admin
// can label a node with anything, so only these keys ship: the pool and
// capacity-type labels of GKE, EKS, Karpenter, AKS and run.ai's simulated
// pools, the well-known instance-type and topology labels, and GKE's
// accelerator, TPU and image-streaming labels.
var inventoryNodeLabels = []string{
	// Pools.
	"cloud.google.com/gke-nodepool", "eks.amazonaws.com/nodegroup", "karpenter.sh/nodepool",
	"kubernetes.azure.com/agentpool", "agentpool", "run.ai/simulated-gpu-node-pool",
	// Capacity type: spot or on-demand.
	"cloud.google.com/gke-spot", "cloud.google.com/gke-preemptible", "eks.amazonaws.com/capacityType",
	"karpenter.sh/capacity-type", "kubernetes.azure.com/scalesetpriority",
	// Machine and place.
	"node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type",
	"topology.kubernetes.io/zone", "topology.kubernetes.io/region",
	"eks.amazonaws.com/compute-type", "kubernetes.azure.com/cluster",
	// GKE's accelerators.
	"cloud.google.com/gke-accelerator", "cloud.google.com/gke-gpu-driver-version",
	"cloud.google.com/gke-gpu-sharing-strategy", "cloud.google.com/gke-gpu-partition-size",
	"cloud.google.com/gke-tpu-accelerator", "cloud.google.com/gke-tpu-topology",
	"cloud.google.com/gke-image-streaming", "cloud.google.com/gke-os-distribution",
}

// inventoryNodeLabelPrefixes ship every Node label in the accelerator
// vendors' own namespaces: NVIDIA's GPU feature discovery, GPU operator and
// MIG manager (nvidia.com/gpu.product, gpu.count, gpu.memory, cuda.driver.*,
// mig.strategy, mig.config.state, gpu.deploy.*) and AMD's node labeller
// (amd.com/gpu.*, beta.amd.com/gpu.*). Each describes the hardware, its
// driver or the operator's state on the node, and each release adds keys,
// so the namespace ships rather than a list that would fall behind.
var inventoryNodeLabelPrefixes = []string{"nvidia.com/", "amd.com/", "beta.amd.com/"}

// inventoryNodeLabelRE matches the Node label keys shipped beside
// inventoryLabels: inventoryNodeLabels, the declared extra keys, and any
// key under inventoryNodeLabelPrefixes.
func inventoryNodeLabelRE(extra []string) string {
	var prefixes, keys []string
	for _, p := range inventoryNodeLabelPrefixes {
		prefixes = append(prefixes, regexp.QuoteMeta(p))
	}
	for _, k := range append(append([]string{}, inventoryNodeLabels...), extra...) {
		keys = append(keys, regexp.QuoteMeta(k))
	}
	return `^((` + strings.Join(prefixes, "|") + `).*|` + strings.Join(keys, "|") + `)$`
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
// "state.terminated.reason"), each copied as an InventoryObject field is,
// and onto Lists, lists inside the element (paths relative to it) shipped
// the same way.
type InventoryList struct {
	Path   string   `json:"path"`
	Fields []string `json:"fields"`
	Max    int      `json:"max"`
	// Lists are the lists inside each element, nested at most
	// inventoryListMaxDepth deep.
	Lists []InventoryList `json:"lists,omitempty"`
}

// inventoryListMaxCap bounds the elements one declared list ships in all:
// its max times the max of every list around it. The statements grow with
// that product, so a nested list's max multiplies, never adds.
const inventoryListMaxCap = 64

// inventoryListMaxDepth is how deep lists nest: a top-level list and two
// inside it (a Kueue ClusterQueue's spec.resourceGroups[].flavors[].resources[]).
const inventoryListMaxDepth = 3

// inventoryGlobalListPaths are the lists every row ships, as paths.
var inventoryGlobalListPaths = func() [][]string {
	var out [][]string
	for _, l := range inventoryLists {
		out = append(out, l.path)
	}
	return out
}()

// inventoryPathOverlap reports whether a is b or lies inside it, or b
// inside a.
func inventoryPathOverlap(a, b []string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) > 0 && slices.Equal(a, b[:len(a)])
}

// validateInventoryLevel checks what one level declares, relative to it:
// an object's fields and lists (outer 1, global the lists every row
// ships), or a list element's (outer the elements around it). What the
// render cannot ship is named, with how to declare it: a path through a
// forbidden segment, a field copying a forbidden leaf whole, and any path
// that steps into a list the declaration itself names (a field or a list
// inside a declared or global list, a field naming or holding one, one
// list path declared twice), since a list ships only element by element.
//
// A path into a list is refused only where it involves InventoryList.Lists,
// which is new: anything inside a list that nests lists, and a list that
// nests lists among its object's own. The same mistake in a declaration
// that validated before nested lists still renders, with today's output,
// and is a warning (KubernetesInventory.Warnings): semver at major 1. A
// field whose value turns out to be a list in the live object is the one
// case no declaration reveals: it is dropped, as documented.
func validateInventoryLevel(where string, fields []string, lists []InventoryList, global [][]string, outer, depth int, warn *[]string) error {
	// problem is refused when strict (the declaration uses nested lists),
	// and otherwise a warning.
	problem := func(strict bool, format string, args ...any) error {
		err := fmt.Errorf(format, args...)
		if strict {
			return err
		}
		*warn = append(*warn, err.Error()+"; it ships nothing, and still renders")
		return nil
	}
	nested := depth > 1
	for _, f := range fields {
		segs, err := inventoryPath(f, true)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		check := func(lp []string, strict bool) error {
			l := strings.Join(lp, ".")
			switch {
			case !inventoryPathOverlap(segs, lp):
				return nil
			case len(segs) > len(lp):
				return problem(strict, "%s: field %q lies inside list %s, which ships only element by element: declare %q in that list's fields", where, f, l, strings.Join(segs[len(lp):], "."))
			case len(segs) == len(lp):
				return problem(strict, "%s: field %q is a list, which never ships as a field: declare it under lists, or remove it from fields", where, f)
			default:
				return problem(strict, "%s: field %q holds list %s, which never ships inside a copied field: name %q's other leaves as fields", where, f, l, f)
			}
		}
		for _, g := range global {
			if err := check(g, nested); err != nil {
				return err
			}
		}
		for _, l := range lists {
			if err := check(strings.Split(l.Path, "."), nested || len(l.Lists) > 0); err != nil {
				return err
			}
		}
	}
	for i, l := range lists {
		segs, err := inventoryPath(l.Path, false)
		if err != nil {
			return fmt.Errorf("%s: list %w", where, err)
		}
		lw := where + ": list " + l.Path
		strict := nested || len(l.Lists) > 0
		for _, g := range global {
			if !inventoryPathOverlap(segs, g) {
				continue
			}
			// The same path as a global list was refused before nested
			// lists.
			if len(segs) == len(g) {
				return fmt.Errorf("%s is already shipped for every object; remove it", lw)
			}
			if err := problem(strict, "%s overlaps %s, which ships for every object; remove it", lw, strings.Join(g, ".")); err != nil {
				return err
			}
		}
		for j, m := range lists {
			mp := strings.Split(m.Path, ".")
			if j == i || !inventoryPathOverlap(segs, mp) {
				continue
			}
			pair := strict || len(m.Lists) > 0
			switch {
			case len(segs) > len(mp):
				err = problem(pair, "%s lies inside list %s: declare it in that list's lists, with the path inside its element (%q)", lw, m.Path, strings.TrimPrefix(l.Path, m.Path+"."))
			case len(segs) == len(mp) && j > i:
				err = problem(pair, "%s is declared twice: merge its fields and lists into one", lw)
			}
			if err != nil {
				return err
			}
		}
		if l.Max < 1 || l.Max > inventoryListMaxCap {
			return fmt.Errorf("%s: max %d must be 1..%d", lw, l.Max, inventoryListMaxCap)
		}
		if outer*l.Max > inventoryListMaxCap {
			return fmt.Errorf("%s: max %d times the %d elements of the lists around it is %d, over the %d one declared list may ship in all: lower a max", lw, l.Max, outer, outer*l.Max, inventoryListMaxCap)
		}
		if len(l.Fields) == 0 && len(l.Lists) == 0 {
			return fmt.Errorf("%s names no fields and no lists", lw)
		}
		if len(l.Lists) > 0 && depth >= inventoryListMaxDepth {
			return fmt.Errorf("%s: lists nest at most %d deep", lw, inventoryListMaxDepth)
		}
		if err := validateInventoryLevel(lw, l.Fields, l.Lists, nil, outer*l.Max, depth+1, warn); err != nil {
			return err
		}
	}
	return nil
}

// validate refuses what the object declares that the render cannot ship,
// appending to warn what it still renders (validateInventoryLevel).
func (o InventoryObject) validate(warn *[]string) error {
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
	for _, l := range o.Labels {
		if l == "" {
			return fmt.Errorf("kubernetes inventory object %s: an empty label key", name)
		}
	}
	return validateInventoryLevel("kubernetes inventory object "+name, o.Fields, o.Lists, inventoryGlobalListPaths, 1, 1, warn)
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

// inventoryStatements are the OTTL log statement groups projecting a
// k8sobjects body onto inventoryFields, inventoryLabels and inventoryLists.
// Each group wipes the body before copying anything back, so whatever fails
// afterwards (a type a path does not expect, an index past a list's end)
// leaves a field out, never the original body in. A pull body is the
// object; a watch body is the envelope `{type, object}`, whose type is kept
// and object projected.
//
// The first group projects the built-in resources' rows. With declared
// InventoryObjects, a second group projects theirs: the global allowlist
// once for all of them, sanitized as a declared field is (only built-in
// schemas guarantee the global fields' value types), then each object's
// own fields, labels and lists, applied only to rows whose
// `k8s.resource.name` attribute (k8sobjects') is that object's resource.
// The groups' conditions split the rows between them, and a declaration
// several objects share renders once, scoped to all of them, so the config
// grows with what is declared, not with how many objects declare it: the
// training objects, Kueue's quota lists included, render in well under
// half a ConfigMap's 1 MiB (TestClusterCollectorConfigStaysSmall). objects must have been
// validated, but what a declared field copies is sanitized whatever was
// declared. A Node also ships extraNodeLabels (KubernetesInventory.NodeLabels).
func inventoryStatements(objects []InventoryObject, extraNodeLabels ...string) []any {
	resource := func(op, r string) string {
		return `log.attributes["k8s.resource.name"] ` + op + " " + strconv.Quote(r)
	}
	var builtinConds, declaredConds, declaredWatch []string
	for _, o := range objects {
		builtinConds = append(builtinConds, resource("!=", o.Resource))
		declaredConds = append(declaredConds, resource("==", o.Resource))
		if o.Mode == "watch" {
			declaredWatch = append(declaredWatch, resource("==", o.Resource))
		}
	}
	builtin := newInventoryProjection([]string{resource("==", "events")})
	for _, f := range inventoryFields {
		builtin.copyField(f...)
	}
	// A Node's labels also ship inventoryNodeLabelRE's keys: copied whole
	// into the cache, cut to those keys, and only then set into the
	// projection, before inventoryLabels' keys are copied in beside them.
	const nodeLabels = `log.cache["node_labels"]`
	nodeCond := `log.attributes["k8s.resource.name"] == "nodes"`
	builtin.add("",
		"set("+nodeLabels+", "+ottlPath(inventoryObj, "metadata", "labels")+") where IsMap("+ottlPath(inventoryObj, "metadata", "labels")+") and "+nodeCond,
		"keep_matching_keys("+nodeLabels+", "+strconv.Quote(inventoryNodeLabelRE(extraNodeLabels))+") where IsMap("+nodeLabels+")",
		"set("+ottlPath(inventoryOut, "metadata", "labels")+", "+nodeLabels+") where IsMap("+nodeLabels+") and Len("+nodeLabels+") > 0",
	)
	for _, l := range inventoryLabels {
		builtin.copyField("metadata", "labels", l)
	}
	for _, l := range inventoryLists {
		builtin.copyList("", l.path, inventoryListSpec{fields: singleKeys(l.fields), max: l.max}, false)
	}
	groups := []any{builtin.group(strings.Join(builtinConds, " and "))}
	if len(objects) == 0 {
		return groups
	}
	declared := newInventoryProjection(declaredWatch)
	// Each object's statements test the row's resource, copied once into
	// the cache.
	declared.add("", "set("+inventoryResource+", log.attributes[\"k8s.resource.name\"])")
	for _, f := range inventoryFields {
		// Top-level type describes built-in Events, not arbitrary CRDs
		// or malformed watch envelopes.
		if len(f) == 1 && f[0] == "type" {
			continue
		}
		declared.copyDeclared("", f...)
	}
	for _, l := range inventoryLabels {
		declared.copyDeclared("", "metadata", "labels", l)
	}
	for _, l := range inventoryLists {
		declared.copyList("", l.path, inventoryListSpec{fields: singleKeys(l.fields), max: l.max}, true)
	}
	// Each object's own declarations: its fields, then its labels, then
	// its lists, as the global projection orders them.
	var fields, labels, lists inventoryDeclarations
	for _, o := range objects {
		for _, f := range o.Fields {
			if p, ok := inventorySafePath(f); ok {
				fields.add(o.Resource, f, p, inventoryListSpec{})
			}
		}
		for _, l := range o.Labels {
			labels.add(o.Resource, l, nil, inventoryListSpec{})
		}
		for _, l := range o.Lists {
			if spec, ok := inventoryListSpecOf(l, 1, 1); ok {
				lists.add(o.Resource, fmt.Sprint(l), spec.path, spec.spec)
			}
		}
	}
	for _, d := range fields.merged() {
		declared.copyDeclared(d.cond(), d.path...)
	}
	for _, d := range labels.merged() {
		declared.copyDeclared(d.cond(), "metadata", "labels", d.key)
	}
	for _, d := range lists.merged() {
		declared.copyList(d.cond(), d.path, d.list, true)
	}
	return append(groups, declared.group(declaredConds...))
}

// inventorySafePath splits a dotted path, refusing one through a forbidden
// segment. The statements never depend on validation for what they copy:
// such a path is skipped here (validation refuses it with the reason), and
// sanitize strips what a copied value holds.
func inventorySafePath(p string) ([]string, bool) {
	segs := strings.Split(p, ".")
	for _, s := range segs {
		if inventoryForbiddenSegments[s] {
			return nil, false
		}
	}
	return segs, true
}

// inventoryListSpec is a list's projection, its paths split: an element's
// fields, how many elements ship, and the lists inside an element.
type inventoryListSpec struct {
	fields [][]string
	max    int
	lists  []inventoryListPath
}

type inventoryListPath struct {
	path []string
	spec inventoryListSpec
}

// inventoryListSpecOf splits a declared list's paths, skipping any through
// a forbidden segment, nesting no deeper than inventoryListMaxDepth and
// shipping no more than inventoryListMaxCap elements in all, validated or
// not. outer is the elements of the lists around it, depth its own. ok is
// false when nothing of it can ship.
func inventoryListSpecOf(l InventoryList, outer, depth int) (inventoryListPath, bool) {
	path, ok := inventorySafePath(l.Path)
	max := min(l.Max, inventoryListMaxCap/outer)
	if !ok || max < 1 {
		return inventoryListPath{}, false
	}
	spec := inventoryListSpec{max: max}
	for _, f := range l.Fields {
		if p, ok := inventorySafePath(f); ok {
			spec.fields = append(spec.fields, p)
		}
	}
	if depth < inventoryListMaxDepth {
		for _, n := range l.Lists {
			if nested, ok := inventoryListSpecOf(n, outer*max, depth+1); ok {
				spec.lists = append(spec.lists, nested)
			}
		}
	}
	return inventoryListPath{path: path, spec: spec}, len(spec.fields) > 0 || len(spec.lists) > 0
}

func singleKeys(keys []string) [][]string {
	out := make([][]string, len(keys))
	for i, k := range keys {
		out[i] = []string{k}
	}
	return out
}

// inventoryDeclaration is one field, label or list some declared objects
// ship, with the resources that declare it.
type inventoryDeclaration struct {
	key       string
	path      []string
	list      inventoryListSpec
	resources []string
}

// cond scopes a declaration's statements to its resources' rows.
func (d inventoryDeclaration) cond() string {
	var c []string
	for _, r := range d.resources {
		c = append(c, inventoryResource+" == "+strconv.Quote(r))
	}
	if len(c) == 1 {
		return c[0]
	}
	return "(" + strings.Join(c, " or ") + ")"
}

// inventoryDeclarations are one kind of the objects' own declarations, in
// declaration order.
type inventoryDeclarations []inventoryDeclaration

func (ds *inventoryDeclarations) add(resource, key string, path []string, list inventoryListSpec) {
	*ds = append(*ds, inventoryDeclaration{key: key, path: path, list: list, resources: []string{resource}})
}

// merged renders a declaration several objects make identically once,
// at its first, scoped to all their rows. The objects' order is kept
// where it can matter: a declaration whose path is another's, or lies
// under it, is never merged, so it runs on each row in its object's order.
func (ds inventoryDeclarations) merged() []inventoryDeclaration {
	var out []inventoryDeclaration
	at := map[string]int{}
	for _, d := range ds {
		alone := false
		for _, e := range ds {
			if e.key != d.key && inventoryPathOverlap(d.path, e.path) {
				alone = true
			}
		}
		if j, ok := at[d.key]; ok && !alone {
			if !slices.Contains(out[j].resources, d.resources[0]) {
				out[j].resources = append(out[j].resources, d.resources[0])
			}
			continue
		}
		if !alone {
			at[d.key] = len(out)
		}
		out = append(out, d)
	}
	return out
}

const (
	inventoryRaw = `log.cache["raw"]`
	inventoryObj = `log.cache["obj"]`
	inventoryOut = `log.cache["out"]`
	// inventoryResource is the row's k8s.resource.name, in the declared
	// objects' group.
	inventoryResource = `log.cache["r"]`
)

// inventoryProjection collects one statement group: the wipe, the copies
// into inventoryOut, and the body rebuilt from it.
type inventoryProjection struct {
	watch string
	st    []string
	lists int
}

// newInventoryProjection starts a group whose rows are watch envelopes
// when one of watchResources holds. Only configured watch resources carry
// envelopes: a pull CRD can have its own object and type fields, and
// neither makes it a watch event.
func newInventoryProjection(watchResources []string) *inventoryProjection {
	watch := "false"
	if len(watchResources) > 0 {
		watch = "((" + strings.Join(watchResources, " or ") + ") and IsMap(" + inventoryRaw + `["object"]) and IsString(` + inventoryRaw + `["type"]) and IsMatch(` + inventoryRaw + `["type"], "^(ADDED|MODIFIED|DELETED|BOOKMARK|ERROR)$"))`
	}
	return &inventoryProjection{watch: watch, st: []string{
		"set(" + inventoryRaw + ", log.body)",
		"set(log.body, {})",
		"set(" + inventoryObj + ", " + inventoryRaw + `["object"]) where ` + watch,
		"set(" + inventoryObj + ", " + inventoryRaw + ") where not " + watch,
	}}
}

// group ends the statements, rebuilding the body from the projection, as
// a transform processor statement group run on the rows where one of
// conditions holds (every row without any).
func (p *inventoryProjection) group(conditions ...string) map[string]any {
	st := append(p.st,
		`set(log.body["type"], `+inventoryRaw+`["type"]) where `+p.watch,
		`set(log.body["object"], `+inventoryOut+") where "+p.watch,
		"set(log.body, "+inventoryOut+") where not "+p.watch,
	)
	g := map[string]any{"context": "log", "statements": strs(st...)}
	var conds []string
	for _, c := range conditions {
		if c != "" {
			conds = append(conds, c)
		}
	}
	if len(conds) > 0 {
		g["conditions"] = strs(conds...)
	}
	return g
}

// add appends statements, each also conditioned on cond when it is set.
func (p *inventoryProjection) add(cond string, st ...string) {
	for _, s := range st {
		switch {
		case cond == "":
		case strings.Contains(s, " where "):
			s += " and " + cond
		default:
			s += " where " + cond
		}
		p.st = append(p.st, s)
	}
}

func (p *inventoryProjection) copyField(path ...string) {
	src := ottlPath(inventoryObj, path...)
	p.add("", "set("+ottlPath(inventoryOut, path...)+", "+src+") where "+src+" != nil")
}

// copyDeclared copies a declared field: never a list (a list ships
// element by element, declared under lists), and a map sanitized.
func (p *inventoryProjection) copyDeclared(cond string, path ...string) {
	p.copyDeclaredFrom(cond, ottlPath(inventoryObj, path...), ottlPath(inventoryOut, path...))
}

// copyDeclaredFrom copies src to dst as copyDeclared does. sanitize keeps
// the copied value inside the boundary validation draws only around the
// paths a declaration names: a map (a CRD's, or a known one such as a
// container's state) is flattened to dotted keys and every key through a
// forbidden segment deleted, however deep it sat, maps inside lists
// included. A flat map (a quantity map) ships unchanged. Neither sanitizing
// statement needs a guard: on a value that is not a map both fail, which
// the processor's error_mode silent leaves at that.
func (p *inventoryProjection) copyDeclaredFrom(cond, src, dst string) {
	p.add(cond,
		"set("+dst+", "+src+") where "+src+" != nil and not IsList("+src+")",
		"flatten("+dst+")",
		"delete_matching_keys("+dst+", "+strconv.Quote(inventoryForbiddenKeyRE)+")")
}

// copyList copies the first max elements of the list at path, each
// projected onto fields: single keys in one map literal, nested paths set
// one by one into the element. A declared list's fields are all set one by
// one, each as copyDeclared copies a field (a list inside the literal
// would fail it, and the element with it), and its lists inside an
// element are copied into it the same way.
func (p *inventoryProjection) copyList(cond string, path []string, l inventoryListSpec, declared bool) {
	p.copyListFrom(cond, ottlPath(inventoryObj, path...), ottlPath(inventoryOut, path...), l, declared)
}

// copyListFrom copies the list at src into dst as copyList does. Each
// element is read into its own alias, one per list and index, and projected
// into its own item, both in the cache. An alias is written once, so an
// element that is null, or an index past the list's end, leaves its alias
// unset however a collector's set treats a nil source: an element is never
// projected from another. Only the statements reading an element and
// setting the list carry cond: on another resource's row the aliases are
// never set, the items are built from nothing, and the list is never set
// from them. A list inside an element reads that element's alias and is set
// into its item, both in the cache, so it needs no cond at all, and gets
// aliases of its own for each element around it. The list is every item,
// cut back to the source's length.
func (p *inventoryProjection) copyListFrom(cond, list, dst string, l inventoryListSpec, declared bool) {
	n := p.lists
	p.lists++
	var items []string
	for i := range l.max {
		elem := fmt.Sprintf(`log.cache["e%d_%d"]`, n, i)
		item := fmt.Sprintf(`log.cache["i%d_%d"]`, n, i)
		items = append(items, item)
		p.add(cond, "set("+elem+", "+list+"["+strconv.Itoa(i)+"])")
		if declared {
			p.add("", "set("+item+", {})")
			for _, f := range l.fields {
				p.copyDeclaredFrom("", ottlPath(elem, f...), ottlPath(item, f...))
			}
			for _, n := range l.lists {
				p.copyListFrom("", ottlPath(elem, n.path...), ottlPath(item, n.path...), n.spec, true)
			}
			continue
		}
		var kv []string
		var nested [][]string
		for _, f := range l.fields {
			if len(f) == 1 {
				kv = append(kv, strconv.Quote(f[0])+": "+ottlPath(elem, f[0]))
			} else {
				nested = append(nested, f)
			}
		}
		// The literal fails on an element that is not a map.
		p.add("", "set("+item+", {"+strings.Join(kv, ", ")+"}) where IsMap("+elem+")")
		for _, f := range nested {
			src := ottlPath(elem, f...)
			p.add("", "set("+ottlPath(item, f...)+", "+src+") where "+src+" != nil")
		}
	}
	p.add(cond,
		"set("+dst+", ["+strings.Join(items, ", ")+"]) where Len("+list+") > 0",
		"delete_index("+dst+", Len("+list+"), "+strconv.Itoa(l.max)+") where Len("+list+") < "+strconv.Itoa(l.max))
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
	// NodeLabels are further metadata.labels keys a Node ships, beside the
	// built-in ones (inventoryNodeLabels, inventoryNodeLabelPrefixes).
	NodeLabels []string `json:"nodeLabels,omitempty"`
}

var durationRE = regexp.MustCompile(`^[0-9]+(ms|s|m|h)$`)

// Warnings are what the inventory declares that ships nothing yet still
// renders, each naming the path and how to declare it: a declaration that
// validated before InventoryList.Lists and steps into a list it names
// (validateInventoryLevel). forge env render prints them. Nil when there
// is none, or when the inventory is refused.
func (c KubernetesInventory) Warnings() []string {
	var warn []string
	if c.validateWarn(&warn) != nil {
		return nil
	}
	return warn
}

func (c KubernetesInventory) validate() error {
	var warn []string
	return c.validateWarn(&warn)
}

func (c KubernetesInventory) validateWarn(warn *[]string) error {
	if c.Cluster == "" {
		return fmt.Errorf("kubernetes inventory: cluster is required")
	}
	for field, v := range map[string]string{"nodeInterval": c.NodeInterval, "workloadInterval": c.WorkloadInterval} {
		if !durationRE.MatchString(v) {
			return fmt.Errorf("kubernetes inventory: %s %q is not a duration like 60s", field, v)
		}
	}
	for _, l := range c.NodeLabels {
		if l == "" {
			return fmt.Errorf("kubernetes inventory: an empty node label key")
		}
	}
	seen := map[string]bool{}
	for _, o := range c.Objects {
		// k8s.resource.name is the plural alone, so two groups' same
		// plural would share one row stream and one projection.
		if seen[o.Resource] {
			return fmt.Errorf("kubernetes inventory: resource %q is declared twice in objects", o.Resource)
		}
		seen[o.Resource] = true
		if err := o.validate(warn); err != nil {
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
				"log_statements": inventoryStatements(c.Objects, c.NodeLabels...),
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
