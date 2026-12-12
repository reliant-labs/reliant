package mlremediate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The labels and annotation the planner reads: the keys the control plane
// derives runs from (control-plane internal/mltraining/assemble.go).
const (
	LabelJobSetUID      = "jobset.sigs.k8s.io/jobset-uid"
	LabelJobSetName     = "jobset.sigs.k8s.io/jobset-name"
	LabelRestartAttempt = "jobset.sigs.k8s.io/restart-attempt"
	LabelQueueName      = "kueue.x-k8s.io/queue-name"
	LabelCompletionIdx  = "batch.kubernetes.io/job-completion-index"
	// AnnotationRemediation is set on a subject a remediation acted on; its
	// value is the action id.
	AnnotationRemediation = "forge.dev/remediation"
)

// poolLabels name a node's pool, first present wins (GKE, EKS, Karpenter,
// AKS); a node with none is in pool "default".
var poolLabels = []string{
	"cloud.google.com/gke-nodepool",
	"eks.amazonaws.com/nodegroup",
	"karpenter.sh/nodepool",
	"kubernetes.azure.com/agentpool",
	"agentpool",
}

// cordoningRules are the control-plane finding rule ids that are a GPU fault
// of the node. xid-app-fault (the application's own error) and
// xid-reset-required (a GPU reset, not a node replacement) never are.
var cordoningRules = map[string]bool{"xid-drain-node": true, "xid-rma-candidate": true, "bad-accelerator": true}

// Condition is one node condition.
type Condition struct {
	Type   string    `json:"type"`
	Status string    `json:"status"`
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
}

// Node is what the planner reads of a node.
type Node struct {
	Name string `json:"name"`
	// Labels are the node's labels (its pool is read from them).
	Labels map[string]string `json:"labels"`
	// Unschedulable is spec.unschedulable.
	Unschedulable bool `json:"unschedulable"`
	// Remediation is the node's forge.dev/remediation annotation, "" when
	// absent.
	Remediation string `json:"remediation"`
	// Conditions are status.conditions, Ready among them.
	Conditions []Condition `json:"conditions"`
	// AcceleratorResource is the vendor resource ("nvidia.com/gpu"), ""
	// for a node without accelerators.
	AcceleratorResource string `json:"accelerator_resource"`
	Capacity            int64  `json:"capacity"`
	Allocatable         int64  `json:"allocatable"`
}

// Owner is one owner reference of a pod.
type Owner struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// Pod is what the planner reads of a pod.
type Pod struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	UID       string            `json:"uid"`
	Node      string            `json:"node"`
	Phase     string            `json:"phase"`
	Labels    map[string]string `json:"labels"`
	Owners    []Owner           `json:"owners"`
	// Created is the pod's creationTimestamp; a run finding that began
	// before every pod of the run's current attempt was created is about
	// an earlier attempt. Zero is unknown (never stale).
	Created time.Time `json:"created"`
}

// Finding is a control-plane signal about a node or a run (a hang, a
// straggler or, rule [RuleLossSpike], a loss spike).
type Finding struct {
	ID         string    `json:"id"`
	RuleID     string    `json:"rule_id"`
	Node       string    `json:"node"`
	ObservedAt time.Time `json:"observed_at"`
	// RunUID names the run a run finding ([RuleRunStalled],
	// [RuleHangDetected], [RuleStragglerRank]) is about: the JobSet UID, or
	// a plain Indexed Job's UID. "" for a node finding.
	RunUID string `json:"run_uid"`
	// Rank and Pod name the rank a finding is about (a straggler, the rank
	// that missed its heartbeat); Pod is "" when no one rank is named.
	Rank int    `json:"rank"`
	Pod  string `json:"pod"`
	// Since is when the finding's condition first held (a run stalled, a
	// rank began straggling), which `after` counts from; zero means
	// ObservedAt. ObservedAt is the latest evaluation, which
	// signal_max_age bounds.
	Since time.Time `json:"since"`
	// Step is the step a loss spike was seen at.
	Step int64 `json:"step,omitempty"`
	// Checkpoints are the run's published checkpoints when the finding
	// carries them as evidence; else the planner reads Input.Checkpoints.
	Checkpoints []Checkpoint `json:"checkpoints,omitempty"`
}

// RuleLossSpike is the control-plane finding rule of a loss spike: a
// [Finding] naming the run (RunUID) and the step.
const RuleLossSpike = "loss-spike"

// Checkpoint is one published checkpoint of a run on the training-run
// ledger: fenced (its attempt held the ledger's epoch when it published, or
// its file claim was accepted) and durable. Only such a checkpoint is a
// rewind target.
type Checkpoint struct {
	// ID is the ledger's id of the checkpoint, the handle a rewind names.
	ID       string `json:"checkpoint_id"`
	PhaseKey string `json:"phase_key"`
	Step     int64  `json:"step"`
	// Attempt is the ledger attempt (1-based) that published it.
	Attempt int `json:"attempt"`
	// URI is the file: URI of its manifest.
	URI string `json:"uri"`
}

// Recent is an action already carried out, for the budget and max_cordoned.
type Recent struct {
	ID      string    `json:"id"`
	Do      string    `json:"do"`
	Subject Subject   `json:"subject"`
	At      time.Time `json:"at"`
}

// Input is everything [Plan] reads.
type Input struct {
	Policy   Policy
	Now      time.Time
	Nodes    []Node
	Pods     []Pod
	Findings []Finding
	// Recent are actions carried out before Now; only the last hour counts.
	Recent []Recent
	// Checkpoints are runs' published checkpoints on the training-run
	// ledger, by run UID: the rewind candidates of a loss spike whose
	// finding carries none.
	Checkpoints map[string][]Checkpoint
}

// Subject is what an action is about.
type Subject struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	UID       string `json:"uid"`
}

// Run is a training run: a JobSet (by UID) or a plain Indexed Job.
type Run struct {
	UID       string `json:"uid"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Kind is "JobSet" or "Job".
	Kind    string `json:"kind"`
	Attempt int    `json:"attempt"`
	Queue   string `json:"queue"`
}

// The states of an [Action].
const (
	StateProposed   = "proposed"
	StateSuppressed = "suppressed"
)

// The reasons an action is suppressed ([Action.Suppression]).
const (
	SuppressedBudget           = "budget"
	SuppressedLastSchedulable  = "last_schedulable_node"
	SuppressedMaxCordoned      = "max_cordoned"
	SuppressedCordonSuppressed = "cordon_suppressed"
)

// Action is one `do` entry on one subject (and run).
type Action struct {
	// ID is deterministic: the same situation has the same id in every host.
	ID string `json:"id"`
	On string `json:"on"`
	Do string `json:"do"`
	// Subject is the node the trigger is about.
	Subject Subject `json:"subject"`
	// Run is the run acted on; nil for a node action.
	Run *Run `json:"run"`
	// Pods are the run's pods on the node (replace and resume).
	Pods []string `json:"pods"`
	// PodRefs are those pods as the plan saw them, in the order of Pods:
	// an executor deletes only the pod of the planned UID, and a resume
	// waits for a replacement of each planned worker.
	PodRefs []PodRef `json:"pod_refs"`
	// State is StateProposed or StateSuppressed.
	State string `json:"state"`
	// Suppression is why a suppressed action is held back, "" otherwise.
	Suppression string `json:"suppression"`
	Reason      string `json:"reason"`
	// Approve is the rule's approve.
	Approve  bool     `json:"approve"`
	Evidence []string `json:"evidence"`
	// Commands are what a person would run, each with an explicit --context.
	Commands []string `json:"commands"`
	// Needs lists the Kubernetes permissions an executor would need ("patch nodes",
	// "delete pods -n research").
	Needs []string `json:"needs"`
	// Rewind is a rewind's target; nil for every other action.
	Rewind *Rewind `json:"rewind,omitempty"`
}

// Rewind is what a rewind action does: open a new attempt of the run from
// a fenced checkpoint before the spike, skipping the spike's data when the
// rule says skip_data.
type Rewind struct {
	Checkpoint Checkpoint `json:"checkpoint"`
	// SpikeStep is the step the loss spike was seen at.
	SpikeStep int64 `json:"spike_step"`
	SkipData  bool  `json:"skip_data"`
	// FromAttempt is the ledger attempt (1-based) rewound: the run's
	// restart attempt + 1. The rewound run's workers begin FromAttempt + 1.
	FromAttempt int `json:"from_attempt"`
}

// The environment a rewound run's workers read (reliant_forge.train): the
// rewind's ConfigMap, which the run's pod template loads with
// envFrom: [{configMapRef: {name: forge-rewind-<JobSet name>, optional: true}}].
const (
	// EnvResumeFrom is the path of the manifest to resume from.
	EnvResumeFrom = "FORGE_RESUME_FROM"
	// EnvResumeAttempt is the attempt (1-based) EnvResumeFrom and
	// EnvSkipData apply to: a later attempt resumes from its newest
	// checkpoint as usual.
	EnvResumeAttempt = "FORGE_RESUME_ATTEMPT"
	// EnvSkipData is the skipped step range "<from>:<to>": the data of steps
	// from+1 through to is skipped.
	EnvSkipData = "FORGE_SKIP_DATA"
	// EnvRewindAction is the action id of the rewind.
	EnvRewindAction = "FORGE_REWIND_ACTION"
	// LabelComponent and ComponentRewind label the rewind's ConfigMap, the
	// only ConfigMaps the executor may write or delete.
	LabelComponent  = "forge.dev/component"
	ComponentRewind = "ml-rewind"
	// RewindConfigMapPrefix prefixes a rewind ConfigMap's name.
	RewindConfigMapPrefix = "forge-rewind-"
)

// RewindConfigMapName is the ConfigMap a JobSet's rewind writes.
func RewindConfigMapName(jobset string) string { return RewindConfigMapPrefix + jobset }

// ResumePath is the local path of a file: URI ("" for any other scheme).
func ResumePath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return ""
	}
	return u.Path
}

// RewindEnv is the rewind's ConfigMap data: what the run's workers read.
func RewindEnv(a Action) map[string]string {
	if a.Rewind == nil {
		return nil
	}
	rw := a.Rewind
	env := map[string]string{
		EnvResumeFrom:    ResumePath(rw.Checkpoint.URI),
		EnvResumeAttempt: strconv.Itoa(rw.FromAttempt + 1),
		EnvRewindAction:  a.ID,
	}
	if rw.SkipData {
		env[EnvSkipData] = strconv.FormatInt(rw.Checkpoint.Step, 10) + ":" + strconv.FormatInt(rw.SpikeStep, 10)
	}
	return env
}

// PodRef is one pod of a run action, as the plan saw it. Its UID pins the
// pod an executor may delete (a pod created since under the same name is
// another pod); its Job and completion index name the worker a resume waits
// to see replaced.
type PodRef struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
	// Job is the pod's owner Job, "" when it has none.
	Job string `json:"job"`
	// Index is the pod's batch.kubernetes.io/job-completion-index, "" when
	// its Job is not Indexed.
	Index string `json:"index"`
}

// PodRefOf is the [PodRef] of a pod.
func PodRefOf(p Pod) PodRef {
	ref := PodRef{Name: p.Name, UID: p.UID, Index: p.Labels[LabelCompletionIdx]}
	for _, o := range p.Owners {
		if o.Kind == "Job" {
			ref.Job = o.Name
			break
		}
	}
	return ref
}

// NodeReport is a node with at least one trigger.
type NodeReport struct {
	Name     string   `json:"name"`
	Pool     string   `json:"pool"`
	Triggers []string `json:"triggers"`
	Evidence []string `json:"evidence"`
	// CordonedBy says who cordoned a node that was already unschedulable:
	// "forge.dev/remediation <id>" or "someone else". "" when schedulable.
	CordonedBy string `json:"cordoned_by"`
}

// NotSelected is a run on a faulty node the policy does not select.
type NotSelected struct {
	Run    Run    `json:"run"`
	Node   string `json:"node"`
	Reason string `json:"reason"`
}

// Result is what [Plan] returns.
type Result struct {
	Cluster      string        `json:"cluster"`
	Mode         string        `json:"mode"`
	PolicyDigest string        `json:"policy_digest"`
	Actions      []Action      `json:"actions"`
	Nodes        []NodeReport  `json:"nodes"`
	NotSelected  []NotSelected `json:"not_selected"`
	Notes        []string      `json:"notes"`
}

// Proposed counts the actions in StateProposed.
func (r Result) Proposed() int {
	n := 0
	for _, a := range r.Actions {
		if a.State == StateProposed {
			n++
		}
	}
	return n
}

// ActionID is the deterministic id of an action: the hex sha256, truncated
// to 32 characters, of (cluster, on, subject kind, subject name, run uid,
// attempt, do).
func ActionID(cluster, on string, subject Subject, runUID string, attempt int, do string) string {
	h := sha256.New()
	for _, s := range []string{cluster, on, subject.Kind, subject.Name, runUID, strconv.Itoa(attempt), do} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// RewindActionID is the id of a loss spike's rewind: [ActionID] with the
// spike's step in place of the attempt. A rewind restarts the run as a new
// attempt while the spike's finding stays open; keyed by the step, that
// attempt plans the same, already applied, action instead of a new rewind.
func RewindActionID(cluster string, subject Subject, runUID string, spikeStep int64) string {
	return ActionID(cluster, TriggerLossSpike, subject, runUID, 0, DoRewind+"@"+strconv.FormatInt(spikeStep, 10))
}

// Plan says what a remediation would do now. It is deterministic: the same
// input gives the same result, actions in the same order with the same ids.
// The policy should have passed [Policy.Validate]; Plan does not re-check it.
func Plan(in Input) Result {
	p := in.Policy
	res := Result{Cluster: p.Cluster, Mode: p.Mode, PolicyDigest: p.Digest(),
		Actions: []Action{}, Nodes: []NodeReport{}, NotSelected: []NotSelected{}, Notes: []string{}}
	if p.Mode == ModeOff {
		res.Notes = append(res.Notes, "mode is off: nothing is planned")
		return res
	}
	pl := newPlanner(in)
	for _, n := range pl.nodes {
		pl.planNode(n, &res)
	}
	pl.planRuns(&res)
	pl.planLossSpikes(&res)
	return res
}

type planner struct {
	in    Input
	nodes []Node
	// pools: pool → node names; cordoned: pool → nodes unschedulable,
	// recently cordoned or cordoned by this plan.
	pools    map[string][]string
	cordoned map[string]map[string]bool
	spent    int
	done     map[string]bool
}

func newPlanner(in Input) *planner {
	pl := &planner{in: in, pools: map[string][]string{}, cordoned: map[string]map[string]bool{}, done: map[string]bool{}}
	pl.nodes = slices.Clone(in.Nodes)
	sort.Slice(pl.nodes, func(i, j int) bool { return pl.nodes[i].Name < pl.nodes[j].Name })
	pool := map[string]string{}
	for _, n := range pl.nodes {
		pn := poolOf(n)
		pool[n.Name] = pn
		pl.pools[pn] = append(pl.pools[pn], n.Name)
		if pl.cordoned[pn] == nil {
			pl.cordoned[pn] = map[string]bool{}
		}
		if n.Unschedulable {
			pl.cordoned[pn][n.Name] = true
		}
	}
	for _, r := range in.Recent {
		if in.Now.Sub(r.At) > time.Hour || r.At.After(in.Now) {
			continue
		}
		pl.spent++
		if r.Do == DoCordonNode && r.Subject.Kind == "Node" {
			if pn, ok := pool[r.Subject.Name]; ok {
				pl.cordoned[pn][r.Subject.Name] = true
			}
		}
	}
	return pl
}

func poolOf(n Node) string {
	for _, k := range poolLabels {
		if v := n.Labels[k]; v != "" {
			return v
		}
	}
	return "default"
}

// trigger is one trigger firing on a node: its evidence and since when it
// has held (zero: unknown).
type trigger struct {
	evidence []string
	since    time.Time
}

func (pl *planner) triggers(n Node) map[string]trigger {
	p := pl.in.Policy
	out := map[string]trigger{}
	add := func(on, ev string, since time.Time) {
		t := out[on]
		t.evidence = append(t.evidence, ev)
		if !since.IsZero() && (t.since.IsZero() || since.Before(t.since)) {
			t.since = since
		}
		out[on] = t
	}
	for _, c := range n.Conditions {
		switch {
		case c.Type == "Ready":
			if c.Status == "False" || c.Status == "Unknown" {
				add(TriggerNodeLost, conditionEvidence(c), c.Since)
			}
		case c.Type == "AcceleratedHardwareReady":
			if c.Status == "False" {
				add(TriggerGPUError, conditionEvidence(c), c.Since)
			}
		case c.Status == "True" && matchCondition(p.GPUConditions, c.Type):
			add(TriggerGPUError, conditionEvidence(c), c.Since)
		}
	}
	if n.AcceleratorResource != "" && n.Allocatable < n.Capacity {
		add(TriggerGPUError, fmt.Sprintf("allocatable %s %d < capacity %d", n.AcceleratorResource, n.Allocatable, n.Capacity), time.Time{})
	}
	maxAge := parseDuration(p.SignalMaxAge)
	fs := slices.Clone(pl.in.Findings)
	sort.Slice(fs, func(i, j int) bool { return fs[i].ID < fs[j].ID })
	for _, f := range fs {
		if f.Node != n.Name || !cordoningRules[f.RuleID] {
			continue
		}
		if age := pl.in.Now.Sub(f.ObservedAt); age > maxAge {
			continue
		}
		add(TriggerGPUError, fmt.Sprintf("finding %s (%s) observed %s", f.ID, f.RuleID, f.ObservedAt.UTC().Format(time.RFC3339)), f.ObservedAt)
	}
	return out
}

func conditionEvidence(c Condition) string {
	s := fmt.Sprintf("condition %s=%s", c.Type, c.Status)
	if c.Reason != "" {
		s += " (" + c.Reason + ")"
	}
	if !c.Since.IsZero() {
		s += " since " + c.Since.UTC().Format(time.RFC3339)
	}
	return s
}

func matchCondition(patterns []string, typ string) bool {
	for _, pat := range patterns {
		if prefix, ok := strings.CutSuffix(pat, "*"); ok {
			if strings.HasPrefix(typ, prefix) {
				return true
			}
		} else if pat == typ {
			return true
		}
	}
	return false
}

// runOnNode is one run's pods on a node.
type runOnNode struct {
	run  Run
	pods []PodRef
}

func (pl *planner) runsOn(node string) []runOnNode {
	byUID := map[string]*runOnNode{}
	for _, pod := range pl.in.Pods {
		if pod.Node != node || pod.Phase == "Succeeded" || pod.Phase == "Failed" {
			continue
		}
		r, ok := runOf(pod)
		if !ok {
			continue
		}
		if e := byUID[r.UID]; e != nil {
			e.pods = append(e.pods, PodRefOf(pod))
			e.run.Attempt = max(e.run.Attempt, r.Attempt)
			continue
		}
		byUID[r.UID] = &runOnNode{run: r, pods: []PodRef{PodRefOf(pod)}}
	}
	out := make([]runOnNode, 0, len(byUID))
	for _, e := range byUID {
		sort.Slice(e.pods, func(i, j int) bool { return e.pods[i].Name < e.pods[j].Name })
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].run, out[j].run
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.UID < b.UID
	})
	return out
}

// runOf maps a pod to its run: a JobSet by its UID label, else a plain
// Indexed Job (its owner Job).
func runOf(pod Pod) (Run, bool) {
	queue := pod.Labels[LabelQueueName]
	if uid := pod.Labels[LabelJobSetUID]; uid != "" {
		attempt, _ := strconv.Atoi(pod.Labels[LabelRestartAttempt])
		return Run{UID: uid, Name: pod.Labels[LabelJobSetName], Namespace: pod.Namespace, Kind: "JobSet", Attempt: attempt, Queue: queue}, true
	}
	if _, indexed := pod.Labels[LabelCompletionIdx]; indexed {
		for _, o := range pod.Owners {
			if o.Kind == "Job" && o.UID != "" {
				return Run{UID: o.UID, Name: o.Name, Namespace: pod.Namespace, Kind: "Job", Queue: queue}, true
			}
		}
	}
	return Run{}, false
}

// selected says whether the policy selects a run, and why not.
func (pl *planner) selected(r Run) (bool, string) {
	p := pl.in.Policy
	if len(p.Namespaces) > 0 && !slices.Contains(p.Namespaces, r.Namespace) {
		return false, fmt.Sprintf("namespace %s is not in the policy's namespaces %v", r.Namespace, p.Namespaces)
	}
	if len(p.Queues) > 0 && !slices.Contains(p.Queues, r.Queue) {
		q := r.Queue
		if q == "" {
			q = "(none)"
		}
		return false, fmt.Sprintf("queue %s is not in the policy's queues %v", q, p.Queues)
	}
	return true, ""
}

func (pl *planner) planNode(n Node, res *Result) {
	trigs := pl.triggers(n)
	if len(trigs) == 0 {
		return
	}
	p := pl.in.Policy
	report := NodeReport{Name: n.Name, Pool: poolOf(n), Triggers: []string{}, Evidence: []string{}}
	for _, on := range []string{TriggerGPUError, TriggerNodeLost} {
		if t, ok := trigs[on]; ok {
			report.Triggers = append(report.Triggers, on)
			report.Evidence = append(report.Evidence, t.evidence...)
		}
	}
	if n.Unschedulable {
		report.CordonedBy = "someone else"
		if n.Remediation != "" {
			report.CordonedBy = AnnotationRemediation + " " + n.Remediation
		}
	}
	res.Nodes = append(res.Nodes, report)

	runs := pl.runsOn(n.Name)
	var selectedRuns []runOnNode
	for _, r := range runs {
		if ok, why := pl.selected(r.run); ok {
			selectedRuns = append(selectedRuns, r)
		} else {
			res.NotSelected = append(res.NotSelected, NotSelected{Run: r.run, Node: n.Name, Reason: why})
		}
	}

	subject := Subject{Kind: "Node", Name: n.Name}
	for _, rule := range p.Rules {
		t, ok := trigs[rule.On]
		if !ok {
			continue
		}
		after := parseDuration(rule.After)
		if after > 0 && (t.since.IsZero() || pl.in.Now.Sub(t.since) < after) {
			res.Notes = append(res.Notes, fmt.Sprintf("%s on %s has not held for %s (after): not yet planned", rule.On, n.Name, rule.After))
			continue
		}
		reason := fmt.Sprintf("%s on node %s: %s", rule.On, n.Name, strings.Join(t.evidence, "; "))
		cordonSuppressed := ""
		for _, do := range rule.Do {
			if do != DoCordonNode {
				continue
			}
			if n.Unschedulable {
				break
			}
			a := pl.action(rule, do, subject, nil, nil, reason, t.evidence)
			if pl.done[actionKey(a)] {
				continue
			}
			cordonSuppressed = pl.guardCordon(n, &a)
			pl.emit(res, a)
		}
		for _, r := range selectedRuns {
			for _, do := range rule.Do {
				if do == DoCordonNode {
					continue
				}
				run := r.run
				a := pl.action(rule, do, subject, &run, r.pods, reason, t.evidence)
				if pl.done[actionKey(a)] {
					continue
				}
				if cordonSuppressed != "" {
					a.State, a.Suppression = StateSuppressed, SuppressedCordonSuppressed
					a.Reason += "; the cordon of " + n.Name + " is suppressed (" + cordonSuppressed + "), so its pods would be rescheduled back onto it"
				} else if do == DoReplace {
					pl.spend(&a)
				}
				pl.emit(res, a)
			}
		}
	}
}

// emit appends an action once: two rules planning the same do for the same
// subject and run (gpu_error and node_lost on one node) give one action.
func (pl *planner) emit(res *Result, a Action) {
	pl.done[actionKey(a)] = true
	res.Actions = append(res.Actions, a)
}

func actionKey(a Action) string {
	key := a.Do + "\x00" + a.Subject.Name + "\x00"
	if a.Run != nil {
		key += a.Run.UID
	}
	return key
}

// guardCordon holds the invariants on a cordon and returns the suppression,
// "" when the cordon is proposed (and counted).
func (pl *planner) guardCordon(n Node, a *Action) string {
	pn := poolOf(n)
	nodes := pl.pools[pn]
	cordoned := pl.cordoned[pn]
	schedulable := 0
	for _, name := range nodes {
		if !cordoned[name] {
			schedulable++
		}
	}
	limit := pl.in.Policy.cordonLimit(len(nodes))
	switch {
	case schedulable <= 1:
		a.State, a.Suppression = StateSuppressed, SuppressedLastSchedulable
		a.Reason += fmt.Sprintf("; %s is the last schedulable node of pool %s: never cordoned", n.Name, pn)
	case len(cordoned)+1 > limit:
		a.State, a.Suppression = StateSuppressed, SuppressedMaxCordoned
		a.Reason += fmt.Sprintf("; pool %s already has %d of %d nodes cordoned (max_cordoned %s allows %d)", pn, len(cordoned), len(nodes), pl.in.Policy.MaxCordoned, limit)
	default:
		if !pl.spend(a) {
			return a.Suppression
		}
		cordoned[n.Name] = true
		return ""
	}
	return a.Suppression
}

// spend takes one action from the hour's budget, or suppresses the action.
// A budget of 0 is propose only: never spent, never suppressed.
func (pl *planner) spend(a *Action) bool {
	limit := pl.in.Policy.MaxActionsPerHour
	if limit == 0 {
		return true
	}
	if pl.spent >= limit {
		a.State, a.Suppression = StateSuppressed, SuppressedBudget
		a.Reason += fmt.Sprintf("; the budget is spent: %d actions in the last hour (max_actions_per_hour %d)", pl.spent, limit)
		return false
	}
	pl.spent++
	return true
}

func (pl *planner) action(rule Rule, do string, subject Subject, run *Run, pods []PodRef, reason string, evidence []string) Action {
	return newAction(pl.in.Policy.Cluster, rule, do, subject, run, pods, reason, evidence)
}

// ResumeFor is the resume the planner pairs with a replace (or a hang's
// restart_workers) action of a rule that declares resume: the same id,
// reason and commands the plan gives it. An executor rebuilds a pending
// resume from one it recorded, after a restart, once the run's pods are
// gone and the plan no longer names that attempt. replace must carry its
// Run.
func ResumeFor(cluster string, replace Action) Action {
	var run *Run
	if replace.Run != nil {
		r := *replace.Run
		run = &r
	}
	return newAction(cluster, Rule{On: replace.On, Approve: replace.Approve}, DoResume, replace.Subject, run,
		slices.Clone(replace.PodRefs), replace.Reason, replace.Evidence)
}

func newAction(cluster string, rule Rule, do string, subject Subject, run *Run, refs []PodRef, reason string, evidence []string) Action {
	pods := make([]string, len(refs))
	for i, r := range refs {
		pods[i] = r.Name
	}
	if refs == nil {
		refs = []PodRef{}
	}
	runUID, attempt := "", 0
	if run != nil {
		runUID, attempt = run.UID, run.Attempt
	}
	id := ActionID(cluster, rule.On, subject, runUID, attempt, do)
	a := Action{ID: id, On: rule.On, Do: do, Subject: subject, Run: run, Pods: pods, PodRefs: refs,
		State: StateProposed, Reason: reason, Approve: rule.Approve, Evidence: slices.Clone(evidence)}
	k := "kubectl --context " + shellQuote(cluster)
	switch do {
	case DoCordonNode:
		a.Commands = []string{
			k + " cordon " + shellQuote(subject.Name),
			k + " annotate node " + shellQuote(subject.Name) + " " + AnnotationRemediation + "=" + id + " --overwrite",
		}
		a.Needs = []string{"patch nodes"}
	case DoReplace:
		a.Commands = []string{k + " -n " + shellQuote(run.Namespace) + " delete pod " + quoteAll(pods) + " --grace-period=30 --wait=false"}
		a.Needs = []string{"delete pods -n " + run.Namespace}
	case DoResume:
		a.Commands = []string{k + " -n " + shellQuote(run.Namespace) + " get pods -l " + runSelector(*run) + " -L " + LabelRestartAttempt}
		a.Needs = []string{"list pods -n " + run.Namespace}
	case DoRestartWorkers:
		a.Commands = []string{k + " -n " + shellQuote(run.Namespace) + " delete pod " + quoteAll(pods) + " --grace-period=30 --wait=false"}
		a.Needs = []string{"delete pods -n " + run.Namespace}
	case DoDump:
		// Record-only: a person collects the dump the ranks wrote (or
		// triggers it through TORCH_NCCL_DEBUG_INFO_PIPE_FILE inside the pod).
		a.Commands = []string{k + " -n " + shellQuote(run.Namespace) + " get events --field-selector reason=ForgeRemediation"}
		a.Needs = []string{"create events -n " + run.Namespace}
	case DoRewind:
		a.Needs = []string{"create configmaps -n " + run.Namespace, "patch configmaps -n " + run.Namespace, "delete pods -n " + run.Namespace}
	}
	return a
}

func runSelector(r Run) string {
	if r.Kind == "Job" {
		return "batch.kubernetes.io/controller-uid=" + r.UID
	}
	return LabelJobSetUID + "=" + r.UID
}

func quoteAll(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = shellQuote(s)
	}
	return strings.Join(q, " ")
}

// shellQuote quotes s for a POSIX shell when it holds anything but the
// characters of a Kubernetes name or context.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:/@=", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// planLossSpikes plans a rewind for each run a fresh loss-spike finding
// names, when a loss_spike rule is declared: to the newest published
// checkpoint before the spike step, from the finding's evidence or the
// ledger's list. A run with no such checkpoint, not running, not a JobSet
// or not selected gets a note (or a not-selected entry) and no action.
func (pl *planner) planLossSpikes(res *Result) {
	p := pl.in.Policy
	var rule *Rule
	for i := range p.Rules {
		if p.Rules[i].On == TriggerLossSpike {
			rule = &p.Rules[i]
		}
	}
	if rule == nil {
		return
	}
	maxAge := parseDuration(p.SignalMaxAge)
	// The earliest spike of each run: rewinding before it rewinds before
	// every later one.
	spikes := map[string]Finding{}
	for _, f := range pl.in.Findings {
		if f.RuleID != RuleLossSpike || f.RunUID == "" || pl.in.Now.Sub(f.ObservedAt) > maxAge {
			continue
		}
		if have, ok := spikes[f.RunUID]; !ok || f.Step < have.Step || (f.Step == have.Step && f.ID < have.ID) {
			spikes[f.RunUID] = f
		}
	}
	uids := make([]string, 0, len(spikes))
	for uid := range spikes {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	for _, uid := range uids {
		f := spikes[uid]
		run, pods, ok := pl.runByUID(uid)
		if !ok {
			res.Notes = append(res.Notes, fmt.Sprintf("loss spike %s on run %s: the run has no running pods, nothing to rewind", f.ID, uid))
			continue
		}
		if run.Kind != "JobSet" {
			res.Notes = append(res.Notes, fmt.Sprintf("loss spike %s on run %s/%s: only a JobSet run is rewound (its restart attempt numbers the ledger's attempts)", f.ID, run.Namespace, run.Name))
			continue
		}
		if ok, why := pl.selected(run); !ok {
			res.NotSelected = append(res.NotSelected, NotSelected{Run: run, Reason: why})
			continue
		}
		if after := parseDuration(rule.After); after > 0 && pl.in.Now.Sub(f.ObservedAt) < after {
			res.Notes = append(res.Notes, fmt.Sprintf("loss_spike on %s/%s has not held for %s (after): not yet planned", run.Namespace, run.Name, rule.After))
			continue
		}
		cands := f.Checkpoints
		if len(cands) == 0 {
			cands = pl.in.Checkpoints[uid]
		}
		target, ok := newestBefore(cands, f.Step)
		if !ok {
			res.Notes = append(res.Notes, fmt.Sprintf("loss spike %s on run %s/%s at step %d: no published (fenced) checkpoint before it, nothing to rewind to", f.ID, run.Namespace, run.Name, f.Step))
			continue
		}
		evidence := []string{fmt.Sprintf("finding %s (%s) at step %d observed %s", f.ID, f.RuleID, f.Step, f.ObservedAt.UTC().Format(time.RFC3339)),
			fmt.Sprintf("checkpoint %s step %d of attempt %d is the newest published before the spike", target.ID, target.Step, target.Attempt)}
		reason := fmt.Sprintf("loss_spike on run %s/%s at step %d: rewind to the fenced checkpoint at step %d", run.Namespace, run.Name, f.Step, target.Step)
		if rule.SkipData {
			reason += fmt.Sprintf(", skipping the data of steps %d to %d", target.Step+1, f.Step)
		}
		subject := Subject{Kind: "JobSet", Name: run.Name, Namespace: run.Namespace, UID: run.UID}
		a := pl.action(*rule, DoRewind, subject, &run, pods, reason, evidence)
		if pl.done[actionKey(a)] {
			continue
		}
		// One rewind per spike: its id names the spike's step, not the
		// attempt, so the attempt the rewind starts does not rewind again
		// while the finding stays open.
		a.ID = RewindActionID(p.Cluster, subject, uid, f.Step)
		a.Rewind = &Rewind{Checkpoint: target, SpikeStep: f.Step, SkipData: rule.SkipData, FromAttempt: run.Attempt + 1}
		a.Commands = rewindCommands(p.Cluster, a)
		pl.spend(&a)
		pl.emit(res, a)
	}
}

// runByUID is a run's newest attempt and its running pods, by name.
func (pl *planner) runByUID(uid string) (Run, []PodRef, bool) {
	var run Run
	var pods []PodRef
	found := false
	for _, pod := range pl.in.Pods {
		if pod.Phase == "Succeeded" || pod.Phase == "Failed" {
			continue
		}
		r, ok := runOf(pod)
		if !ok || r.UID != uid {
			continue
		}
		if !found || r.Attempt > run.Attempt {
			run = r
		}
		found = true
		pods = append(pods, PodRefOf(pod))
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	return run, pods, found
}

// newestBefore is the published checkpoint of the highest step below step
// (the lowest id on a tie).
func newestBefore(cands []Checkpoint, step int64) (Checkpoint, bool) {
	var best Checkpoint
	found := false
	for _, c := range cands {
		if c.Step >= step || c.ID == "" || ResumePath(c.URI) == "" {
			continue
		}
		if !found || c.Step > best.Step || (c.Step == best.Step && c.ID < best.ID) {
			best, found = c, true
		}
	}
	return best, found
}

// rewindCommands are what a person runs for a rewind: the ConfigMap the
// run's workers read, then the restart. The ledger's record and fence is the
// executor's (RewindMlRun); by hand, run them only after it.
func rewindCommands(cluster string, a Action) []string {
	k := "kubectl --context " + shellQuote(cluster)
	ns := shellQuote(a.Run.Namespace)
	env := RewindEnv(a)
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	create := k + " -n " + ns + " create configmap " + shellQuote(RewindConfigMapName(a.Run.Name))
	for _, key := range keys {
		create += " --from-literal=" + shellQuote(key+"="+env[key])
	}
	create += " --dry-run=client -o yaml | " + k + " apply -f -"
	return []string{
		create,
		k + " -n " + ns + " delete pod -l " + runSelector(*a.Run) + "," + LabelRestartAttempt + "=" + strconv.Itoa(a.Run.Attempt) +
			" --grace-period=" + strconv.FormatInt(RewindGraceSeconds, 10) + " --wait=false",
	}
}

// RewindGraceSeconds is the grace period of the pods a rewind deletes: long enough
// for the SDK to end its attempt on the ledger, short enough that the gang
// restarts quickly.
const RewindGraceSeconds int64 = 30
