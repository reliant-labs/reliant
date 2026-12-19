package mlremediator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// The run CRDs the executor watches when the cluster serves them.
var (
	gvkJobSet   = schema.GroupVersionKind{Group: "jobset.x-k8s.io", Version: "v1alpha2", Kind: "JobSet"}
	gvkTrainJob = schema.GroupVersionKind{Group: "trainer.kubeflow.org", Version: "v1alpha1", Kind: "TrainJob"}
	gvkWorkload = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "Workload"}
)

func typesUID(s string) types.UID { return types.UID(s) }

// LoadPolicy reads and validates the mounted policy document, and refuses
// an act policy the executor cannot carry out (checkActPolicy).
func LoadPolicy(path string) (mlremediate.Policy, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return mlremediate.Policy{}, fmt.Errorf("read the policy: %w", err)
	}
	var p mlremediate.Policy
	if err := json.Unmarshal(raw, &p); err != nil {
		return mlremediate.Policy{}, fmt.Errorf("decode the policy %s: %w", path, err)
	}
	if err := p.Validate(); err != nil {
		return mlremediate.Policy{}, fmt.Errorf("the policy %s is invalid: %w", path, err)
	}
	if err := checkActPolicy(p); err != nil {
		return mlremediate.Policy{}, fmt.Errorf("the policy %s cannot be carried out: %w", path, err)
	}
	return p, nil
}

// checkActPolicy refuses mode act without namespaces (the executor acts
// only in the training namespaces the policy names, a Role in each) or
// without rules (nothing to carry out): forge.Remediation refuses both at
// render. It is the executor's check, not Policy.Validate's, whose accepted
// documents never shrink.
func checkActPolicy(p mlremediate.Policy) error {
	if p.Mode != mlremediate.ModeAct {
		return nil
	}
	var errs []error
	if len(p.Namespaces) == 0 {
		errs = append(errs, errors.New("mode act needs namespaces: an executor acts only in the training namespaces the policy declares"))
	}
	if len(p.Rules) == 0 {
		errs = append(errs, errors.New("mode act declares no rules: there is nothing to carry out"))
	}
	return errors.Join(errs...)
}

// Executor plans, records and reports. Start it as a leader-elected
// runnable: only the leader plans and reports.
type Executor struct {
	Policy   mlremediate.Policy
	Version  string
	Identity string
	// Namespace is the executor's own namespace: its Lease's, and the only
	// one its replayable record is written to and read from.
	Namespace string
	// Cache reads Nodes, Pods and the run CRDs; Kube writes Events and runs
	// the self-check; Discovery detects the run CRDs.
	Cache     cache.Cache
	Reader    client.Reader
	Kube      kubernetes.Interface
	Discovery discovery.DiscoveryInterface
	CP        ControlPlane
	Log       logr.Logger
	Now       func() time.Time
	// Debounce is how long a burst of changes is gathered before planning
	// (default 2s); PullBackoff the wait after a failed pull (default 10s).
	Debounce    time.Duration
	PullBackoff time.Duration
	// Dynamic patches a JobSet's completion annotation in mode act; nil
	// skips the mark. ResumeTimeout bounds a resume's wait for the next
	// attempt (default 10m).
	Dynamic       dynamic.Interface
	ResumeTimeout time.Duration
	// Replan is how often the executor plans with no cluster change and
	// no pull (default 30s): a rule's `after` (node_lost after 5m) becomes
	// eligible by the clock alone, so a quiet cluster, or an executor with
	// no control plane, must still replan once the deadline passes.
	Replan time.Duration
	// Ledger is the training-run ledger a loss spike's rewind reads its
	// candidates from and records and fences through first; nil plans no
	// rewind from the ledger and fails one in act.
	Ledger Ledger

	trigger  chan struct{}
	recorder Recorder
	buffer   Buffer

	mu       sync.Mutex
	reported map[string]bool
	history  []Report
	signals  []Signal
	work     Work
	crds     []schema.GroupVersionKind

	// Act mode's state (act.go).
	resumes    map[string]*pendingResume
	failedSeen map[string]bool
	// notesSeen are the plan notes already logged.
	notesSeen  map[string]bool
	halted     bool
	haltReason string
	cpSawHalt  bool
	workFresh  bool
	resumedAt  time.Time

	// The ledger's published checkpoints, by run UID, and when read.
	ledgerCache map[string]cachedCheckpoints
}

// cachedCheckpoints is one run's published checkpoints as last read.
type cachedCheckpoints struct {
	at  time.Time
	cps []mlremediate.Checkpoint
}

// checkpointsTTL is how long a run's checkpoint list is reused between
// plans: a rewind target older than a checkpoint interval is still fenced.
const checkpointsTTL = 30 * time.Second

// NeedLeaderElection makes the manager start the executor on the leader
// only.
func (e *Executor) NeedLeaderElection() bool { return true }

func (e *Executor) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Poke asks for a plan soon.
func (e *Executor) Poke() {
	select {
	case e.trigger <- struct{}{}:
	default:
	}
}

// Init sets up the trigger and the informers' handlers. Call it before the
// manager starts.
func (e *Executor) Init(ctx context.Context) error {
	e.trigger = make(chan struct{}, 1)
	e.recorder = Recorder{Kube: e.Kube, Namespace: e.Namespace}
	e.reported = map[string]bool{}
	e.buffer.Max = maxQueuedReports
	poke := toolscache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { e.Poke() },
		UpdateFunc: func(any, any) { e.Poke() },
		DeleteFunc: func(any) { e.Poke() },
	}
	if e.Cache == nil {
		return nil
	}
	for _, obj := range []client.Object{&corev1.Node{}, &corev1.Pod{}} {
		inf, err := e.Cache.GetInformer(ctx, obj)
		if err != nil {
			return err
		}
		if _, err := inf.AddEventHandler(poke); err != nil {
			return err
		}
	}
	for _, gvk := range []schema.GroupVersionKind{gvkJobSet, gvkTrainJob, gvkWorkload} {
		if !served(e.Discovery, gvk) {
			e.Log.Info("CRD not served; not watched", "kind", gvk.Kind, "group", gvk.Group)
			continue
		}
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		inf, err := e.Cache.GetInformer(ctx, u)
		if err != nil {
			return err
		}
		if _, err := inf.AddEventHandler(poke); err != nil {
			return err
		}
		e.crds = append(e.crds, gvk)
		e.Log.Info("watching", "kind", gvk.Kind)
	}
	return nil
}

// served reports whether the API server serves gvk.
func served(d discovery.DiscoveryInterface, gvk schema.GroupVersionKind) bool {
	if d == nil {
		return false
	}
	l, err := d.ServerResourcesForGroupVersion(gvk.GroupVersion().String())
	if err != nil {
		return false
	}
	for _, r := range l.APIResources {
		if r.Kind == gvk.Kind {
			return true
		}
	}
	return false
}

// Watched names the run CRDs the executor found and watches.
func (e *Executor) Watched() []schema.GroupVersionKind { return e.crds }

// Start runs until ctx ends: replays the local record, then plans on every
// debounced change, every pull and every Replan tick, and flushes reports.
func (e *Executor) Start(ctx context.Context) error {
	if e.trigger == nil {
		if err := e.Init(ctx); err != nil {
			return err
		}
	}
	if err := e.replay(ctx); err != nil {
		if e.Policy.Mode == mlremediate.ModeAct {
			return err
		}
		e.Log.Error(err, "replay the local record (continuing without it)")
	}
	debounce := e.Debounce
	if debounce <= 0 {
		debounce = 2 * time.Second
	}
	replan := e.Replan
	if replan <= 0 {
		replan = 30 * time.Second
	}
	tick := time.NewTicker(replan)
	defer tick.Stop()
	// Start returns only once the pull loop has: nothing of the executor
	// runs after the manager stops it.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.pullLoop(ctx) }()
	defer wg.Wait()
	e.Poke()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-e.trigger:
		case <-tick.C:
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(debounce):
		}
		if err := e.PlanOnce(ctx); err != nil {
			e.Log.Error(err, "plan")
		}
		e.Flush(ctx)
	}
}

// replay restores the local record: the reports (history, budget, the
// queue to the control plane) and, in act, the resumes still pending.
func (e *Executor) replay(ctx context.Context) error {
	rs, err := e.recorder.Replay(ctx)
	if err != nil {
		return fmt.Errorf("replay the local record: %w", err)
	}
	e.mu.Lock()
	for _, r := range rs {
		if e.reported[r.Key()] {
			continue
		}
		e.reported[r.Key()] = true
		e.history = append(e.history, r)
		e.buffer.Add(r)
	}
	if e.Policy.Mode == mlremediate.ModeAct {
		e.restoreResumesLocked()
	}
	e.mu.Unlock()
	e.Log.Info("replayed the local record", "reports", len(rs))
	return nil
}

func (e *Executor) pullLoop(ctx context.Context) {
	backoff := e.PullBackoff
	if backoff <= 0 {
		backoff = 10 * time.Second
	}
	cursor := ""
	for ctx.Err() == nil {
		info := ExecutorInfo{Version: e.Version, PolicyDigest: e.Policy.Digest(), Mode: e.Policy.Mode,
			Leader: e.Identity, Permissions: e.SelfCheck(ctx)}
		w, err := e.CP.Pull(ctx, cursor, info)
		if errors.Is(err, ErrOffline) {
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				e.Log.Error(err, "pull work")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			// Replan and retry the queued reports on the same beat.
			e.Poke()
			continue
		}
		cursor = w.Cursor
		e.mu.Lock()
		e.work = w
		e.workFresh = true
		e.signals = w.Signals
		e.mu.Unlock()
		e.Poke()
	}
}

// SelfCheck is what the executor actually holds: the rules of a
// SelfSubjectRulesReview in its own namespace (cluster-wide rules included),
// one "<verb> <resource>[/<sub>] [-n <ns>]" entry per verb and resource.
func (e *Executor) SelfCheck(ctx context.Context) []string {
	if e.Kube == nil {
		return nil
	}
	rv, err := e.Kube.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authorizationv1.SelfSubjectRulesReview{
		Spec: authorizationv1.SelfSubjectRulesReviewSpec{Namespace: e.Namespace}}, metav1.CreateOptions{})
	if err != nil {
		return []string{"error " + err.Error()}
	}
	return FormatRules(rv.Status.ResourceRules, e.Namespace)
}

// FormatRules renders resource rules as the self-check's entries, sorted.
// A rule whose resourceNames are pinned names them after a colon.
func FormatRules(rules []authorizationv1.ResourceRule, ns string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rules {
		for _, v := range r.Verbs {
			for _, res := range r.Resources {
				name := res
				if len(r.APIGroups) > 0 && r.APIGroups[0] != "" && r.APIGroups[0] != "*" {
					name = res + "." + r.APIGroups[0]
				}
				if len(r.ResourceNames) > 0 {
					name += ":" + strings.Join(r.ResourceNames, ",")
				}
				s := v + " " + name
				if ns != "" {
					s += " -n " + ns
				}
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// Input gathers the planner's input from the informers' cache.
func (e *Executor) Input(ctx context.Context) (mlremediate.Input, error) {
	in := mlremediate.Input{Policy: e.Policy, Now: e.now()}
	var nodes corev1.NodeList
	if err := e.Reader.List(ctx, &nodes); err != nil {
		return in, fmt.Errorf("list nodes: %w", err)
	}
	for i := range nodes.Items {
		in.Nodes = append(in.Nodes, NodeOf(&nodes.Items[i]))
	}
	var pods corev1.PodList
	if err := e.Reader.List(ctx, &pods); err != nil {
		return in, fmt.Errorf("list pods: %w", err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed || p.DeletionTimestamp != nil {
			continue
		}
		in.Pods = append(in.Pods, PodOf(p))
	}
	e.mu.Lock()
	var spiked []string
	for _, s := range e.signals {
		in.Findings = append(in.Findings, mlremediate.Finding{ID: s.FindingID, RuleID: s.RuleID, Node: s.Node, ObservedAt: s.ObservedAt,
			RunUID: s.RunUID, Rank: s.Rank, Pod: s.Pod, Since: s.Since, Step: int64(s.Step)})
		if s.RuleID == mlremediate.RuleLossSpike && s.RunUID != "" {
			spiked = append(spiked, s.RunUID)
		}
	}
	in.Recent = e.recentLocked(in.Now)
	e.mu.Unlock()
	in.Checkpoints = e.ledgerCheckpoints(ctx, spiked, in.Now)
	return in, nil
}

// ledgerCheckpoints reads the published checkpoints of each spiked run from
// the ledger, reusing a list read within checkpointsTTL. A run whose list
// cannot be read gets none: the planner notes it has nothing to rewind to.
func (e *Executor) ledgerCheckpoints(ctx context.Context, runs []string, now time.Time) map[string][]mlremediate.Checkpoint {
	if e.Ledger == nil || len(runs) == 0 {
		return nil
	}
	out := map[string][]mlremediate.Checkpoint{}
	for _, uid := range runs {
		e.mu.Lock()
		c, ok := e.ledgerCache[uid]
		e.mu.Unlock()
		if ok && now.Sub(c.at) < checkpointsTTL {
			out[uid] = c.cps
			continue
		}
		got, err := e.Ledger.Checkpoints(ctx, uid)
		if err != nil {
			if !errors.Is(err, ErrOffline) {
				e.Log.Error(err, "read the run's published checkpoints", "run", uid)
			}
			continue
		}
		cps := make([]mlremediate.Checkpoint, 0, len(got))
		for _, g := range got {
			cps = append(cps, g.Checkpoint())
		}
		e.mu.Lock()
		if e.ledgerCache == nil {
			e.ledgerCache = map[string]cachedCheckpoints{}
		}
		e.ledgerCache[uid] = cachedCheckpoints{at: now, cps: cps}
		e.mu.Unlock()
		out[uid] = cps
	}
	return out
}

// NodeOf is what the planner reads of a Node, as `forge ml remediation
// plan` reads it.
func NodeOf(n *corev1.Node) mlremediate.Node {
	out := mlremediate.Node{Name: n.Name, Labels: n.Labels, Unschedulable: n.Spec.Unschedulable,
		Remediation: n.Annotations[mlremediate.AnnotationRemediation]}
	for _, c := range n.Status.Conditions {
		out.Conditions = append(out.Conditions, mlremediate.Condition{
			Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Since: c.LastTransitionTime.Time})
	}
	if acc, ok := mldiscover.NodeAcceleratorOf(n); ok && acc.DetectedBy == mldiscover.DetectedByResource {
		out.AcceleratorResource, out.Capacity, out.Allocatable = acc.Resource, acc.Capacity, acc.Allocatable
	}
	return out
}

// PodOf is what the planner reads of a Pod.
func PodOf(p *corev1.Pod) mlremediate.Pod {
	out := mlremediate.Pod{Namespace: p.Namespace, Name: p.Name, UID: string(p.UID), Node: p.Spec.NodeName,
		Phase: string(p.Status.Phase), Labels: p.Labels, Created: p.CreationTimestamp.Time}
	for _, o := range p.OwnerReferences {
		out.Owners = append(out.Owners, mlremediate.Owner{Kind: o.Kind, Name: o.Name, UID: string(o.UID)})
	}
	return out
}

// PlanOnce plans now and records every action not reported yet: in
// recommend, a proposal (or a suppression); in act, what Act did.
func (e *Executor) PlanOnce(ctx context.Context) error {
	if e.Policy.Mode == mlremediate.ModeAct {
		e.syncHalt(ctx)
	}
	in, err := e.Input(ctx)
	if err != nil {
		return err
	}
	res := mlremediate.Plan(in)
	e.logNotes(res.Notes)
	if e.Policy.Mode == mlremediate.ModeAct {
		e.act(ctx, res, in.Now)
		return nil
	}
	for _, r := range proposals(res, in.Now) {
		e.Emit(ctx, r)
	}
	return nil
}

// logNotes logs each plan note once (why a trigger was not planned).
func (e *Executor) logNotes(notes []string) {
	e.mu.Lock()
	var fresh []string
	if e.notesSeen == nil {
		e.notesSeen = map[string]bool{}
	}
	for _, n := range notes {
		if !e.notesSeen[n] {
			e.notesSeen[n] = true
			fresh = append(fresh, n)
		}
	}
	e.mu.Unlock()
	for _, n := range fresh {
		e.Log.Info("plan note", "note", n)
	}
}

// proposals are a plan's reports when nothing is carried out: each action
// proposed, or suppressed with its reason.
func proposals(res mlremediate.Result, now time.Time) []Report {
	var reports []Report
	for _, a := range res.Actions {
		t := TransitionProposed
		if a.State == mlremediate.StateSuppressed {
			t = TransitionSuppressed
		}
		reports = append(reports, Report{Action: a, Transition: t, OccurrenceID: OccurrenceOnce, Reason: a.Suppression, At: now})
	}
	return reports
}

// Emit records a report once (its Event) and queues it for the control
// plane. A report whose key was emitted before is dropped.
func (e *Executor) Emit(ctx context.Context, r Report) {
	e.mu.Lock()
	if e.reported[r.Key()] {
		e.mu.Unlock()
		return
	}
	e.reported[r.Key()] = true
	e.history = append(e.history, r)
	e.mu.Unlock()
	if err := e.recorder.Record(ctx, r); err != nil {
		e.Log.Error(err, "record", "key", r.Key())
	}
	e.buffer.Add(r)
	e.Log.Info("remediation", "transition", r.Transition, "do", r.Action.Do, "action", r.Action.ID, "node", r.Action.Subject.Name, "reason", r.Reason)
}

// History is every report emitted or replayed, for the budget and tests.
func (e *Executor) History() []Report {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Report(nil), e.history...)
}

// Flush sends queued reports, in batches of 100, until the queue is empty
// or a send fails (they stay queued for the next flush).
func (e *Executor) Flush(ctx context.Context) {
	for {
		batch := e.buffer.Peek(100)
		if len(batch) == 0 {
			return
		}
		err := e.CP.Report(ctx, e.Policy.Digest(), e.Policy.Mode, batch)
		if errors.Is(err, ErrOffline) {
			return
		}
		if err != nil {
			e.Log.Error(err, "report", "queued", e.buffer.Len())
			return
		}
		e.buffer.Ack(batch)
	}
}

// Queued is the number of reports waiting for the control plane.
func (e *Executor) Queued() int { return e.buffer.Len() }
