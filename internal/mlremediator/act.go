package mlremediator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// Act mode (docs/proposals/ml-remediation.md §2.5, §3, §4): check, act,
// mark. Each action of the plan is carried out at most once:
//
//   - check: an action already reported applied (its Event, replayed after a
//     restart) or whose subject carries forge.dev/remediation=<its id> is
//     done, and is reported, never repeated;
//   - act: cordon_node patches spec.unschedulable and the annotation;
//     replace deletes the run's pods on the node, only the pods of the
//     planned UIDs that still belong to the run (short grace, UID
//     precondition), and only once the node is cordoned or not Ready as
//     the API server reads it now: it never cordons on its own, so every
//     cordon passes the planner's guards and budget; resume waits, after
//     its own run's replace was applied, for the next attempt (a Ready
//     replacement of every planned worker) and then marks the JobSet's
//     completion annotation, with a UID and resourceVersion precondition.
//     A pending resume is rebuilt from the replayed record after a
//     restart or a leader change;
//   - mark: every transition is reported with an occurrence id and recorded
//     as an Event.
//
// Guards, before acting: the planner's invariants (max_cordoned, the last
// schedulable node) and budget, counted from the local record; a budget of
// 0 is propose only (§4.1), so act then proposes as recommend does; a halt
// (R7) turns every action into a suppressed proposal; a rule with
// approve = True waits for a pulled approval of this action id, this policy
// digest, not expired.

// The reasons a report gives.
const (
	ReasonStale         = "stale"
	ReasonConfigSkew    = "config_skew"
	ReasonBudget        = "budget"
	ReasonAwaitApproval = "awaiting_approval"
	ReasonHalted        = "halted"
	ReasonResumeTimeout = "resume_timeout"
	// ReasonDumpRequested is an applied dump's reason: the request is
	// recorded (an Event on each of the run's pods, reason ForgeRemediation,
	// action dump), never carried out by the executor.
	ReasonDumpRequested = "dump_requested: record-only, the executor never execs into a pod"
	// ReasonAwaitCordon is a replace whose planned cordon has not taken
	// effect yet (it waits for approval, or its patch failed).
	ReasonAwaitCordon = "awaiting_cordon"
	// ReasonNodeSchedulable is a replace refused because the node is Ready
	// and schedulable and nothing in the plan cordons it: the run's pods
	// would be rescheduled straight back onto it.
	ReasonNodeSchedulable = "node_schedulable"
)

// errNodeSchedulable is replace's refusal on a Ready, schedulable node.
var errNodeSchedulable = errors.New(ReasonNodeSchedulable)

// The JobSet the executor marks on completion.
var gvrJobSet = schema.GroupVersionResource{Group: "jobset.x-k8s.io", Version: "v1alpha2", Resource: "jobsets"}

// replaceGrace is the grace period of a run's pods replace deletes: short,
// so the gang restarts quickly; the run checkpoints, it does not drain.
const replaceGrace int64 = 5

// pendingResume is a resume waiting for the run's next attempt.
type pendingResume struct {
	action  mlremediate.Action
	replace string // the replace action id, written on the JobSet
	since   time.Time
	// approved is whether the resume may complete. A resume retained
	// after replace or rebuilt from replay carries no authorization when
	// approve = True and waits for its own approval (resumeApproval).
	approved bool
}

func (e *Executor) resumeTimeout() time.Duration {
	if e.ResumeTimeout > 0 {
		return e.ResumeTimeout
	}
	return 10 * time.Minute
}

// halted reports whether the executor is halted, and why.
func (e *Executor) haltState() (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.work.Halted {
		return true, "control plane: " + e.work.HaltReason
	}
	return e.halted, e.haltReason
}

// act carries out a plan in mode act and returns nothing: every transition
// is emitted as it happens. A budget of 0 is propose only (§4.1): the plan
// is reported as recommend reports it and nothing is carried out.
func (e *Executor) act(ctx context.Context, res mlremediate.Result, now time.Time) {
	if e.Policy.MaxActionsPerHour == 0 {
		for _, r := range proposals(res, now) {
			e.Emit(ctx, r)
		}
		return
	}
	planned := map[string]mlremediate.Action{}
	for _, a := range res.Actions {
		planned[plannedKey(a.Do, a.Subject.Name, a.Run)] = a
	}
	for _, a := range res.Actions {
		e.actOne(ctx, a, planned, now)
	}
	e.checkResumes(ctx, now)
}

// plannedKey names an action of a plan: its do, its node and, for a run
// action, its run, so the runs sharing a failed node never stand in for one
// another.
func plannedKey(do, node string, run *mlremediate.Run) string {
	key := do + "\x00" + node + "\x00"
	if run != nil {
		key += run.UID
	}
	return key
}

func (e *Executor) wasApplied(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.history {
		if r.Action.ID == id && r.Transition == TransitionApplied {
			return true
		}
	}
	return false
}

func (e *Executor) emitOnce(ctx context.Context, a mlremediate.Action, transition, reason string, now time.Time) {
	e.Emit(ctx, Report{Action: a, Transition: transition, OccurrenceID: OccurrenceOnce, Reason: reason, At: now})
}

// emitFailed reports a failed attempt once per (action, reason): a fresh
// occurrence id the first time, so a later failure for another reason is
// its own event, and replanning the same refusal adds none.
func (e *Executor) emitFailed(ctx context.Context, a mlremediate.Action, reason string, now time.Time) {
	key := a.ID + "\x00" + reason
	e.mu.Lock()
	if e.failedSeen == nil {
		e.failedSeen = map[string]bool{}
	}
	for _, r := range e.history {
		if r.Action.ID == a.ID && r.Transition == TransitionFailed && r.Reason == reason {
			e.failedSeen[key] = true
		}
	}
	seen := e.failedSeen[key]
	e.failedSeen[key] = true
	e.mu.Unlock()
	if seen {
		return
	}
	e.Emit(ctx, Report{Action: a, Transition: TransitionFailed, OccurrenceID: uuid.NewString(), Reason: reason, At: now})
}

func (e *Executor) actOne(ctx context.Context, a mlremediate.Action, planned map[string]mlremediate.Action, now time.Time) {
	if e.wasApplied(a.ID) {
		return
	}
	approval, hasApproval := e.approvalFor(a.ID)

	if a.State == mlremediate.StateSuppressed {
		if hasApproval && a.Suppression == mlremediate.SuppressedBudget {
			e.emitFailed(ctx, a, ReasonBudget, now)
		}
		e.emitOnce(ctx, a, TransitionSuppressed, a.Suppression, now)
		if a.Suppression == mlremediate.SuppressedBudget {
			e.halt(ctx, fmt.Sprintf("max_actions_per_hour %d reached at %s", e.Policy.MaxActionsPerHour, now.UTC().Format(time.RFC3339)))
		}
		return
	}
	if halted, why := e.haltState(); halted {
		// R7: a halted executor only proposes.
		e.emitOnce(ctx, a, TransitionSuppressed, ReasonHalted+": "+why, now)
		return
	}
	if a.Approve {
		switch {
		case !hasApproval:
			e.emitOnce(ctx, a, TransitionProposed, ReasonAwaitApproval, now)
			return
		case approval.PolicyDigest != e.Policy.Digest():
			e.emitFailed(ctx, a, ReasonConfigSkew, now)
			return
		case approval.ExpiresAt.IsZero() || !approval.ExpiresAt.After(now):
			e.emitFailed(ctx, a, ReasonStale, now)
			return
		}
	}
	// resume and dump change nothing on the cluster, so they spend no
	// budget (the planner does not count them either).
	if a.Do != mlremediate.DoResume && a.Do != mlremediate.DoDump && !e.spendBudget(now) {
		// The planner counted the same record, so this is a race with an
		// action applied since: treat it as the cap.
		e.emitOnce(ctx, a, TransitionSuppressed, ReasonBudget, now)
		e.halt(ctx, "max_actions_per_hour reached")
		return
	}
	var err error
	switch a.Do {
	case mlremediate.DoCordonNode:
		err = e.cordon(ctx, a.Subject.Name, a.ID)
	case mlremediate.DoReplace:
		err = e.replace(ctx, a)
		if errors.Is(err, errNodeSchedulable) {
			if _, cordonPlanned := planned[plannedKey(mlremediate.DoCordonNode, a.Subject.Name, nil)]; cordonPlanned {
				// The plan cordons the node, but the cordon has not
				// taken effect: replace waits for it.
				e.emitOnce(ctx, a, TransitionProposed, ReasonAwaitCordon, now)
				return
			}
			e.emitFailed(ctx, a, ReasonNodeSchedulable, now)
			return
		}
	case mlremediate.DoRestartWorkers:
		err = e.restartWorkers(ctx, a)
	case mlremediate.DoDump:
		err = e.requestDump(ctx, a, now)
	case mlremediate.DoResume:
		// A resume waits for its own run's restart: the replace of the
		// run on this node, else the run's restart_workers.
		replaceID := ""
		restart, ok := planned[plannedKey(mlremediate.DoReplace, a.Subject.Name, a.Run)]
		if !ok {
			restart, ok = planned[plannedKey(mlremediate.DoRestartWorkers, a.Subject.Name, a.Run)]
		}
		if ok {
			if !e.wasApplied(restart.ID) {
				return
			}
			replaceID = restart.ID
		}
		e.queueResume(a, replaceID, now)
		return
	case mlremediate.DoRewind:
		err = e.rewind(ctx, a)
	default:
		return
	}
	if err != nil {
		e.emitFailed(ctx, a, err.Error(), now)
		return
	}
	reason := ""
	if a.Do == mlremediate.DoDump {
		reason = ReasonDumpRequested
	}
	e.emitOnce(ctx, a, TransitionApplied, reason, now)
	if a.Do == mlremediate.DoReplace || a.Do == mlremediate.DoRestartWorkers {
		// Keep recovery pending even if its approval arrives after the
		// deleted pods disappear from the planner's input.
		e.mu.Lock()
		e.restoreResumesLocked()
		e.mu.Unlock()
	}
}

// spendBudget is the executor's own count over the sliding hour, from its
// local record (§4.1): authoritative for acting.
func (e *Executor) spendBudget(now time.Time) bool {
	limit := e.Policy.MaxActionsPerHour
	if limit == 0 {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.recentLocked(now)) < limit
}

func (e *Executor) approvalFor(id string) (Approval, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ap := range e.work.Approved {
		if ap.ActionID == id {
			return ap, true
		}
	}
	return Approval{}, false
}

// cordon marks the node unschedulable and annotates it with the action id.
// A node already annotated with that id is done.
func (e *Executor) cordon(ctx context.Context, node, id string) error {
	n, err := e.Kube.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get node: %w", err)
	}
	if n.Annotations[mlremediate.AnnotationRemediation] == id && n.Spec.Unschedulable {
		return nil
	}
	patch, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{mlremediate.AnnotationRemediation: id},
			"resourceVersion": n.ResourceVersion},
		"spec": map[string]any{"unschedulable": true},
	})
	if _, err := e.Kube.CoreV1().Nodes().Patch(ctx, node, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("cordon: %w", err)
	}
	return nil
}

// replace deletes the run's pods on the node, so its failure policy
// restarts the gang elsewhere. It acts only once the node is unschedulable
// or not Ready, read fresh from the API server (errNodeSchedulable
// otherwise): a cordon that failed or waits for approval never lets the
// pods come straight back, and replace never cordons on its own, outside
// the planner's guards and budget. It deletes only the pods the plan saw,
// by UID: a pod created since under a planned name (another run's, or the
// next attempt's) is never touched.
func (e *Executor) replace(ctx context.Context, a mlremediate.Action) error {
	if a.Run == nil {
		return fmt.Errorf("replace without a run")
	}
	if done, err := e.jobSetMarked(ctx, a); err == nil && done {
		return nil
	}
	n, err := e.Kube.CoreV1().Nodes().Get(ctx, a.Subject.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get node: %w", err)
	}
	if !n.Spec.Unschedulable && nodeReady(n) {
		return errNodeSchedulable
	}
	if len(a.PodRefs) != len(a.Pods) {
		return fmt.Errorf("replace without the planned pods' UIDs: nothing deleted")
	}
	grace := replaceGrace
	for _, ref := range a.PodRefs {
		pod, err := e.Kube.CoreV1().Pods(a.Run.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get pod %s: %w", ref.Name, err)
		}
		if ref.UID == "" || string(pod.UID) != ref.UID || pod.Spec.NodeName != a.Subject.Name || !podOfRun(pod, *a.Run) {
			continue // not the pod the plan named: gone, rescheduled, or another pod under its name
		}
		uid := pod.UID
		err = e.Kube.CoreV1().Pods(a.Run.Namespace).Delete(ctx, ref.Name, metav1.DeleteOptions{
			GracePeriodSeconds: &grace, Preconditions: &metav1.Preconditions{UID: &uid}})
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("delete pod %s: %w", ref.Name, err)
		}
	}
	return nil
}

// restartWorkers deletes the pods of the run's current attempt, so JobSet's
// failure policy restarts the gang (a hang the failure policy cannot see).
// It deletes only the pods the plan saw, by UID, as replace does: a pod of a
// later attempt, one recreated under a planned name (a new UID), or another
// run's pod is never touched.
func (e *Executor) restartWorkers(ctx context.Context, a mlremediate.Action) error {
	if a.Run == nil {
		return fmt.Errorf("restart_workers without a run")
	}
	if done, err := e.jobSetMarked(ctx, a); err == nil && done {
		return nil
	}
	if len(a.PodRefs) != len(a.Pods) {
		return fmt.Errorf("restart_workers without the planned pods' UIDs: nothing deleted")
	}
	grace := replaceGrace
	for _, ref := range a.PodRefs {
		pod, err := e.Kube.CoreV1().Pods(a.Run.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get pod %s: %w", ref.Name, err)
		}
		if ref.UID == "" || string(pod.UID) != ref.UID || !podOfRun(pod, *a.Run) {
			continue // not the pod the plan named: gone, restarted, or another pod under its name
		}
		uid := pod.UID
		err = e.Kube.CoreV1().Pods(a.Run.Namespace).Delete(ctx, ref.Name, metav1.DeleteOptions{
			GracePeriodSeconds: &grace, Preconditions: &metav1.Preconditions{UID: &uid}})
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("delete pod %s: %w", ref.Name, err)
		}
	}
	return nil
}

// requestDump records a flight-recorder dump request: an Event on each of
// the run's pods (reason ForgeRemediation, action dump). It changes nothing
// in the pods: PyTorch's on-demand trigger (TORCH_NCCL_DEBUG_INFO_PIPE_FILE)
// is a named pipe inside the rank's container, which only pods/exec or a
// volume the executor does not hold could reach. The ranks dump on their own
// NCCL timeout (TORCH_NCCL_DUMP_ON_TIMEOUT), and the training SDK may watch
// these Events to dump on request.
func (e *Executor) requestDump(ctx context.Context, a mlremediate.Action, now time.Time) error {
	if a.Run == nil {
		return fmt.Errorf("dump without a run")
	}
	at := metav1.NewTime(now)
	for _, name := range a.Pods {
		sum := sha256.Sum256([]byte(a.ID + "\x00" + name))
		ev := &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "forge-remediation-dump." + hex.EncodeToString(sum[:])[:24], Namespace: a.Run.Namespace,
				Annotations: map[string]string{mlremediate.AnnotationRemediation: a.ID, AnnotationDumpRequest: a.ID}},
			InvolvedObject:      corev1.ObjectReference{Kind: "Pod", Name: name, Namespace: a.Run.Namespace, APIVersion: "v1"},
			Reason:              EventReason,
			Message:             "flight-recorder dump requested by " + a.ID + ": " + a.Reason,
			Type:                corev1.EventTypeNormal,
			Source:              corev1.EventSource{Component: EventSource},
			ReportingController: "forge.dev/" + EventSource,
			ReportingInstance:   EventSource,
			Action:              mlremediate.DoDump,
			FirstTimestamp:      at,
			LastTimestamp:       at,
			Count:               1,
		}
		if len(ev.Message) > 1024 {
			ev.Message = ev.Message[:1024]
		}
		if _, err := e.Kube.CoreV1().Events(a.Run.Namespace).Create(ctx, ev, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("record the dump request on pod %s: %w", name, err)
		}
	}
	return nil
}

// podOfRun says whether a live pod still belongs to the planned run: a
// JobSet's pod by its UID label at the planned attempt or before, a plain
// Job's by its owner's UID.
func podOfRun(p *corev1.Pod, run mlremediate.Run) bool {
	if run.Kind == "JobSet" {
		attempt, err := strconv.Atoi(p.Labels[mlremediate.LabelRestartAttempt])
		return p.Labels[mlremediate.LabelJobSetUID] == run.UID && err == nil && attempt <= run.Attempt
	}
	for _, o := range p.OwnerReferences {
		if o.Kind == "Job" && string(o.UID) == run.UID {
			return true
		}
	}
	return false
}

func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// queueResume waits for the run's next attempt; replaceID is the id of
// the run's own replace ("" when the rule replaces nothing).
func (e *Executor) queueResume(a mlremediate.Action, replaceID string, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.resumes == nil {
		e.resumes = map[string]*pendingResume{}
	}
	if _, ok := e.resumes[a.ID]; ok {
		return
	}
	e.resumes[a.ID] = &pendingResume{action: a, replace: replaceID, since: now, approved: true}
}

// restoreResumesLocked rebuilds the resumes pending when the executor last
// stopped, from the replayed record: every applied replace or
// restart_workers of a rule that declares resume whose resume was neither
// applied nor timed out. Once it deleted the run's pods the plan no longer
// names that attempt, so without this a restart or a leader change would lose
// the recovery check, its timeout and the JobSet's completion mark. The
// resume keeps the replace's time as its start. Restoring authorizes
// nothing: a resume of a rule with approve = True completes only on its own
// approval (resumeApproval). Hold e.mu.
func (e *Executor) restoreResumesLocked() {
	closed := map[string]bool{}
	for _, r := range e.history {
		if r.Action.Do == mlremediate.DoResume && (r.Transition == TransitionApplied ||
			r.Transition == TransitionFailed && r.Reason == ReasonResumeTimeout) {
			closed[r.Action.ID] = true
		}
	}
	for _, r := range e.history {
		restart := r.Action.Do == mlremediate.DoReplace || r.Action.Do == mlremediate.DoRestartWorkers
		if r.Transition != TransitionApplied || !restart || r.Action.Run == nil || !e.ruleResumes(r.Action.On) {
			continue
		}
		res := mlremediate.ResumeFor(e.Policy.Cluster, r.Action)
		if closed[res.ID] {
			continue
		}
		if e.resumes == nil {
			e.resumes = map[string]*pendingResume{}
		}
		if _, ok := e.resumes[res.ID]; !ok {
			e.resumes[res.ID] = &pendingResume{action: res, replace: r.Action.ID, since: r.At, approved: !res.Approve}
		}
	}
}

// ruleResumes says whether the policy's rule for a trigger declares resume.
func (e *Executor) ruleResumes(on string) bool {
	for _, rule := range e.Policy.Rules {
		if rule.On == on && slices.Contains(rule.Do, mlremediate.DoResume) {
			return true
		}
	}
	return false
}

// checkResumes applies each pending resume whose run restarted (the
// restart-attempt label moved and every pod of the new attempt is Ready)
// and fails one past ResumeTimeout. A JobSet's completion annotation is
// written once the resume is applied.
func (e *Executor) checkResumes(ctx context.Context, now time.Time) {
	e.mu.Lock()
	var pend []*pendingResume
	for _, p := range e.resumes {
		pend = append(pend, p)
	}
	e.mu.Unlock()
	for _, p := range pend {
		a := p.action
		if !e.resumeApproval(ctx, p, now) {
			continue
		}
		ok, err := e.restarted(ctx, a)
		switch {
		case err == nil && ok:
			a.Reason += "; restarted"
			e.Emit(ctx, Report{Action: p.action, Transition: TransitionApplied, OccurrenceID: OccurrenceOnce,
				TimeToResumeSeconds: int64(now.Sub(p.since).Seconds()), At: now})
			if p.action.Run != nil && p.action.Run.Kind == "JobSet" {
				mark := p.replace
				if mark == "" {
					mark = p.action.ID
				}
				if err := e.markJobSet(ctx, p.action, mark); err != nil {
					e.Log.Error(err, "mark the JobSet's completion", "jobset", p.action.Run.Name)
				}
			}
		case now.Sub(p.since) > e.resumeTimeout():
			e.emitFailed(ctx, p.action, ReasonResumeTimeout, now)
		default:
			continue
		}
		e.mu.Lock()
		delete(e.resumes, a.ID)
		e.mu.Unlock()
	}
	if len(pend) > 0 {
		time.AfterFunc(2*time.Second, e.Poke)
	}
}

// resumeApproval says whether a pending resume may complete. One actOne
// queued was authorized there. One rebuilt from the record of a rule with
// approve = True needs the approval actOne would have required: of this
// resume's id, this policy digest, not expired. Without one it waits (until
// its timeout); a wrong digest or an expired approval fails it.
func (e *Executor) resumeApproval(ctx context.Context, p *pendingResume, now time.Time) bool {
	e.mu.Lock()
	approved := p.approved
	e.mu.Unlock()
	if approved {
		return true
	}
	a := p.action
	approval, ok := e.approvalFor(a.ID)
	switch {
	case !ok:
		if now.Sub(p.since) > e.resumeTimeout() {
			e.emitFailed(ctx, a, ReasonResumeTimeout, now)
			e.dropResume(a.ID)
			return false
		}
		e.emitOnce(ctx, a, TransitionProposed, ReasonAwaitApproval, now)
		return false
	case approval.PolicyDigest != e.Policy.Digest():
		e.emitFailed(ctx, a, ReasonConfigSkew, now)
		e.dropResume(a.ID)
		return false
	case approval.ExpiresAt.IsZero() || !approval.ExpiresAt.After(now):
		e.emitFailed(ctx, a, ReasonStale, now)
		e.dropResume(a.ID)
		return false
	}
	e.mu.Lock()
	p.approved = true
	e.mu.Unlock()
	return true
}

func (e *Executor) dropResume(id string) {
	e.mu.Lock()
	delete(e.resumes, id)
	e.mu.Unlock()
}

// restarted says whether the run's next attempt is up: every planned
// worker (its Job and completion index) has a Ready replacement, and every
// live pod of the next attempt is Ready. For a JobSet the next attempt is
// the pods of a restart-attempt above the action's; for a plain Job, the
// pods that are not the planned ones (by UID). A sibling that was never on
// the faulty node, Ready all along, replaces no planned worker.
func (e *Executor) restarted(ctx context.Context, a mlremediate.Action) (bool, error) {
	if a.Run == nil {
		return false, fmt.Errorf("resume without a run")
	}
	if len(a.PodRefs) == 0 {
		return false, fmt.Errorf("resume without the planned pods")
	}
	sel := mlremediate.LabelJobSetUID + "=" + a.Run.UID
	if a.Run.Kind == "Job" {
		sel = "batch.kubernetes.io/controller-uid=" + a.Run.UID
	}
	pods, err := e.Kube.CoreV1().Pods(a.Run.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return false, err
	}
	old := map[string]bool{}
	waiting := map[string]bool{}
	for _, r := range a.PodRefs {
		old[r.UID] = true
		waiting[workerKey(r)] = true
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.DeletionTimestamp != nil || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if a.Run.Kind == "JobSet" {
			attempt, _ := strconv.Atoi(p.Labels[mlremediate.LabelRestartAttempt])
			if attempt <= a.Run.Attempt {
				continue
			}
		} else if old[string(p.UID)] {
			continue
		}
		if !podReady(p) {
			return false, nil
		}
		delete(waiting, workerKey(mlremediate.PodRefOf(PodOf(p))))
	}
	return len(waiting) == 0, nil
}

// workerKey names the worker a pod is: its Job and completion index, which
// its replacement keeps.
func workerKey(r mlremediate.PodRef) string { return r.Job + "\x00" + r.Index }

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// jobSetMarked says whether the run's JobSet already carries this action's
// completion annotation (a restart after marking repeats nothing).
func (e *Executor) jobSetMarked(ctx context.Context, a mlremediate.Action) (bool, error) {
	if e.Dynamic == nil || a.Run == nil || a.Run.Kind != "JobSet" {
		return false, nil
	}
	js, err := e.Dynamic.Resource(gvrJobSet).Namespace(a.Run.Namespace).Get(ctx, a.Run.Name, metav1.GetOptions{})
	if err != nil {
		return false, err
	}
	return string(js.GetUID()) == a.Run.UID && js.GetAnnotations()[mlremediate.AnnotationRemediation] == a.ID, nil
}

// markJobSetAttempts bounds markJobSet's retries of a patch that lost a race.
const markJobSetAttempts = 5

// errJobSetReplaced is markJobSet's refusal of a JobSet of another UID.
var errJobSetReplaced = errors.New("JobSet is another run now")

// markJobSet writes the completion annotation with a JSON patch whose test
// ops pin the JobSet's UID and resourceVersion, so a replaced JobSet (same
// name, new UID) cannot inherit the record. The JobSet controller writes the
// JobSet's status as the next attempt's pods turn Ready, which is exactly
// when the resume applies, so a patch whose resourceVersion went stale is
// read again and retried; the resume is not re-queued, so one lost race
// would otherwise leave the run unmarked for good.
func (e *Executor) markJobSet(ctx context.Context, a mlremediate.Action, id string) error {
	if e.Dynamic == nil {
		return nil
	}
	var err error
	for attempt := 0; attempt < markJobSetAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		if err = e.markJobSetOnce(ctx, a, id); err == nil || errors.Is(err, errJobSetReplaced) {
			return err
		}
	}
	return err
}

func (e *Executor) markJobSetOnce(ctx context.Context, a mlremediate.Action, id string) error {
	js, err := e.Dynamic.Resource(gvrJobSet).Namespace(a.Run.Namespace).Get(ctx, a.Run.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if string(js.GetUID()) != a.Run.UID {
		return fmt.Errorf("%w: %s/%s (uid %s, want %s)", errJobSetReplaced, a.Run.Namespace, a.Run.Name, js.GetUID(), a.Run.UID)
	}
	if js.GetAnnotations()[mlremediate.AnnotationRemediation] == id {
		return nil
	}
	ops := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": a.Run.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": js.GetResourceVersion()},
	}
	if js.GetAnnotations() == nil {
		ops = append(ops, map[string]any{"op": "add", "path": "/metadata/annotations", "value": map[string]string{mlremediate.AnnotationRemediation: id}})
	} else {
		ops = append(ops, map[string]any{"op": "add", "path": "/metadata/annotations/forge.dev~1remediation", "value": id})
	}
	patch, _ := json.Marshal(ops)
	_, err = e.Dynamic.Resource(gvrJobSet).Namespace(a.Run.Namespace).Patch(ctx, a.Run.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
	return err
}

// ── rewind (slice 7) ──────────────────────────────────────────────────

// rewind carries out a loss spike's rewind, in this order so the fence holds
// before anything restarts:
//
//  1. the JobSet is still the run the plan named (its UID);
//  2. the ledger records the rewind and fences the rewound attempt
//     (RewindMlRun): from that commit on, a publish of the old attempt is
//     refused, so a worker still running cannot publish past the spike;
//  3. the ConfigMap forge-rewind-<JobSet> (owned by the JobSet, labelled
//     forge.dev/component=ml-rewind) carries FORGE_RESUME_FROM, the attempt
//     it applies to and FORGE_SKIP_DATA, which the run's pod template loads
//     with envFrom (optional), so the next attempt's workers read them;
//  4. the pods of the rewound attempt are deleted, so JobSet's failure
//     policy restarts the gang as the next attempt.
//
// Every step is idempotent: the ledger answers a retried action id the
// same, the ConfigMap is applied server-side, and a pod of a later attempt
// is never deleted.
func (e *Executor) rewind(ctx context.Context, a mlremediate.Action) error {
	if a.Run == nil || a.Rewind == nil {
		return fmt.Errorf("rewind without a run or a checkpoint")
	}
	if e.Ledger == nil {
		return fmt.Errorf("no control plane: a rewind is recorded and fenced on the training-run ledger before the run restarts")
	}
	if e.Dynamic == nil {
		return fmt.Errorf("no dynamic client to read the JobSet")
	}
	js, err := e.Dynamic.Resource(gvrJobSet).Namespace(a.Run.Namespace).Get(ctx, a.Run.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get the JobSet: %w", err)
	}
	if string(js.GetUID()) != a.Run.UID {
		return fmt.Errorf("JobSet %s/%s is another run now (uid %s, want %s)", a.Run.Namespace, a.Run.Name, js.GetUID(), a.Run.UID)
	}
	rw := *a.Rewind
	got, err := e.Ledger.Rewind(ctx, RewindRequest{ActionID: a.ID, RunID: a.Run.UID, PhaseKey: rw.Checkpoint.PhaseKey,
		FromAttempt: rw.FromAttempt, CheckpointID: rw.Checkpoint.ID, SpikeStep: Int64(rw.SpikeStep), SkipData: rw.SkipData,
		Namespace: a.Run.Namespace})
	if err != nil {
		return fmt.Errorf("record the rewind on the ledger: %w", err)
	}
	// The ledger's answer is authoritative: its checkpoint and attempt. A
	// retried action id is answered with the rewind it first recorded, even
	// when this plan saw a newer attempt (a partial restart the JobSet
	// already turned into the next attempt): the attempt it opened is
	// got.Attempt, so the one rewound is got.Attempt - 1 (1-based), restart
	// attempt got.Attempt - 2.
	if got.Attempt < 2 {
		return fmt.Errorf("the ledger's rewind names attempt %d, not an attempt after a rewound one: nothing restarted", got.Attempt)
	}
	if got.Checkpoint.CheckpointID != "" {
		rw.Checkpoint = got.Checkpoint.Checkpoint()
	}
	rw.FromAttempt = got.Attempt - 1
	a.Rewind = &rw
	if err := e.applyRewindConfigMap(ctx, a, js.GetName(), js.GetUID()); err != nil {
		return err
	}
	return e.restartAttempt(ctx, a, rw.FromAttempt-1)
}

// applyRewindConfigMap writes the env the rewound attempt's workers read,
// server-side applied, owned by the JobSet so it goes with the run.
func (e *Executor) applyRewindConfigMap(ctx context.Context, a mlremediate.Action, jobset string, uid types.UID) error {
	ctrl := false
	cm := map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":        mlremediate.RewindConfigMapName(jobset),
			"namespace":   a.Run.Namespace,
			"labels":      map[string]string{mlremediate.LabelComponent: mlremediate.ComponentRewind},
			"annotations": map[string]string{mlremediate.AnnotationRemediation: a.ID},
			"ownerReferences": []map[string]any{{"apiVersion": gvrJobSet.GroupVersion().String(), "kind": "JobSet",
				"name": jobset, "uid": string(uid), "controller": ctrl}},
		},
		"data": mlremediate.RewindEnv(a),
	}
	body, _ := json.Marshal(cm)
	force := true
	if _, err := e.Kube.CoreV1().ConfigMaps(a.Run.Namespace).Patch(ctx, mlremediate.RewindConfigMapName(jobset), types.ApplyPatchType, body,
		metav1.PatchOptions{FieldManager: LeaseName, Force: &force}); err != nil {
		return fmt.Errorf("write the rewind's ConfigMap: %w", err)
	}
	return nil
}

// restartAttempt deletes the run's pods of the rewound attempt, so JobSet
// restarts the gang as the next attempt. attempt is the JobSet restart
// attempt (0-based) the ledger fenced, never the plan's: a pod is deleted
// only when it is one the plan saw (its UID, as a precondition) and is
// still of the run at exactly that attempt, so a retry after a partial
// restart never deletes the attempt the rewind started.
func (e *Executor) restartAttempt(ctx context.Context, a mlremediate.Action, attempt int) error {
	if len(a.PodRefs) != len(a.Pods) {
		return fmt.Errorf("rewind without the planned pods' UIDs: nothing deleted")
	}
	grace := mlremediate.RewindGraceSeconds
	for _, ref := range a.PodRefs {
		pod, err := e.Kube.CoreV1().Pods(a.Run.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get pod %s: %w", ref.Name, err)
		}
		if ref.UID == "" || string(pod.UID) != ref.UID || pod.DeletionTimestamp != nil ||
			pod.Labels[mlremediate.LabelJobSetUID] != a.Run.UID || pod.Labels[mlremediate.LabelRestartAttempt] != strconv.Itoa(attempt) {
			continue // gone, going, another pod under its name, or not of the rewound attempt
		}
		uid := pod.UID
		err = e.Kube.CoreV1().Pods(a.Run.Namespace).Delete(ctx, ref.Name, metav1.DeleteOptions{
			GracePeriodSeconds: &grace, Preconditions: &metav1.Preconditions{UID: &uid}})
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("delete pod %s: %w", ref.Name, err)
		}
	}
	return nil
}

// ── the halt (R7) ─────────────────────────────────────────────────────

// halt stops acting until a person resumes the executor: the Lease gets
// forge.dev/remediation-halted, which removing (kubectl annotate lease
// forge-ml-remediator forge.dev/remediation-halted-) resumes it when the
// control plane is unreachable; ResumeMlRemediation resumes it otherwise.
func (e *Executor) halt(ctx context.Context, why string) {
	e.mu.Lock()
	already := e.halted
	e.halted, e.haltReason = true, why
	e.mu.Unlock()
	if already {
		return
	}
	e.Log.Info("halted", "reason", why)
	if err := e.setLeaseHalt(ctx, why); err != nil {
		e.Log.Error(err, "annotate the Lease with the halt")
	}
}

// syncHalt reads the halt from the Lease (a person removing the annotation
// resumes) and from the control plane (a pull that reported the halt and
// then no longer does means ResumeMlRemediation ran).
func (e *Executor) syncHalt(ctx context.Context) {
	if e.Kube == nil {
		return
	}
	lease, err := e.Kube.CoordinationV1().Leases(e.Namespace).Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		return
	}
	reason, onLease := lease.Annotations[AnnotationHalted]
	e.mu.Lock()
	cpHalted := e.work.Halted
	if cpHalted && e.halted {
		e.cpSawHalt = true
	}
	resumedByCP := e.halted && e.cpSawHalt && !cpHalted && e.workFresh
	wasHalted := e.halted
	switch {
	case onLease && !e.halted:
		e.halted, e.haltReason = true, reason
	case wasHalted && (!onLease || resumedByCP):
		e.halted, e.haltReason, e.cpSawHalt = false, "", false
		e.resumedAt = e.now()
	}
	nowHalted := e.halted
	e.mu.Unlock()
	if wasHalted && !nowHalted {
		e.Log.Info("resumed", "by", map[bool]string{true: "control plane", false: "lease annotation removed"}[resumedByCP])
		if onLease {
			_ = e.setLeaseHalt(ctx, "")
		}
	}
}

func (e *Executor) setLeaseHalt(ctx context.Context, why string) error {
	var patch []byte
	if why == "" {
		patch = []byte(`{"metadata":{"annotations":{"` + AnnotationHalted + `":null}}}`)
	} else {
		patch, _ = json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{AnnotationHalted: why}}})
	}
	_, err := e.Kube.CoordinationV1().Leases(e.Namespace).Patch(ctx, LeaseName, types.MergePatchType, patch, metav1.PatchOptions{})
	return err
}

// Halted says whether the executor is halted (for tests and logs).
func (e *Executor) Halted() bool {
	h, _ := e.haltState()
	return h
}
