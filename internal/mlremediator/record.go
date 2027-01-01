package mlremediator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// The executor's local record (R6): a Kubernetes Event per reported
// transition, on the Node (and, for a run action, on the run's JobSet), so
// `kubectl describe` shows what was done even when the control plane never
// heard of it; and the replayable copy of the report, on the executor's
// Lease in its own namespace. Only that copy is replayed: Events in the
// workload namespaces (and in "default", where the Node's land) are writable
// by tenants, so a report read from one could be forged.
const (
	// EventReason is the reason of every Event the executor writes.
	EventReason = "ForgeRemediation"
	// EventSource is the reporting component of those Events.
	EventSource = "forge-ml-remediator"
	// LeaseName is the executor's leader-election Lease, in its namespace:
	// the involved object of the replayable report's Event.
	LeaseName = "forge-ml-remediator"
	// AnnotationReport holds the report's JSON on its Event in the
	// executor's namespace, so a restarted executor can replay it with its
	// original occurrence id.
	AnnotationReport = "forge.dev/remediation-report"
	// AnnotationTransition and AnnotationOccurrence name the transition and
	// its occurrence id, for a person reading the Event.
	AnnotationTransition = "forge.dev/remediation-transition"
	AnnotationOccurrence = "forge.dev/remediation-occurrence"
	// AnnotationHalted is set on the executor's Lease while a budget halt
	// holds (R7); removing it resumes the executor.
	AnnotationHalted = "forge.dev/remediation-halted"
	// AnnotationDumpRequest is set, to the action id, on the Event that
	// requests a rank's flight-recorder dump (do = "dump"): what a training
	// SDK watches for.
	AnnotationDumpRequest = "forge.dev/remediation-dump-request"
)

// eventName is deterministic in the report's key, so recording the same
// transition twice creates one Event (the second Create is AlreadyExists).
func eventName(r Report, subject string) string {
	sum := sha256.Sum256([]byte(r.Key() + "\x00" + subject))
	return "forge-remediation." + hex.EncodeToString(sum[:])[:24]
}

// errNoNamespace refuses a record or replay without the executor's
// namespace: listing Events in "" would read every namespace.
var errNoNamespace = errors.New("the executor's namespace is unset (POD_NAMESPACE): the replayable record is kept only there")

// Recorder writes and replays the local record.
type Recorder struct {
	Kube kubernetes.Interface
	// Namespace is the executor's own namespace, which only the executor
	// and cluster administrators write: the replayable copy of each report
	// is written, and replay reads, only there.
	Namespace string
}

// Record writes the report's Events: the replayable copy on the executor's
// Lease in Namespace, and the descriptive ones on the Node (namespace
// "default", as kubectl does for a cluster-scoped object) and, for a run
// action, on the run's JobSet or Job in its namespace; an action whose
// subject is the run itself (hang) gets no Node Event.
func (rec Recorder) Record(ctx context.Context, r Report) error {
	if rec.Namespace == "" {
		return errNoNamespace
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("%s %s %s: %s", r.Transition, r.Action.Do, r.Action.ID, r.Action.Reason)
	if r.Reason != "" {
		msg += " (" + r.Reason + ")"
	}
	if len(msg) > 1024 {
		msg = msg[:1024]
	}
	typ := corev1.EventTypeNormal
	if r.Transition == TransitionFailed || r.Transition == TransitionSuppressed {
		typ = corev1.EventTypeWarning
	}
	targets := []corev1.ObjectReference{
		{Kind: "Lease", Name: LeaseName, Namespace: rec.Namespace, APIVersion: "coordination.k8s.io/v1"},
	}
	// A run trigger's action (hang) is about the run, not a node: its
	// descriptive Event goes on the run alone.
	if k := r.Action.Subject.Kind; k == "" || k == "Node" {
		targets = append(targets, corev1.ObjectReference{Kind: "Node", Name: r.Action.Subject.Name, APIVersion: "v1"})
	}
	if run := r.Action.Run; run != nil {
		ref := corev1.ObjectReference{Kind: run.Kind, Name: run.Name, Namespace: run.Namespace, UID: typesUID(run.UID)}
		if run.Kind == "JobSet" {
			ref.APIVersion = "jobset.x-k8s.io/v1alpha2"
		} else {
			ref.APIVersion = "batch/v1"
		}
		targets = append(targets, ref)
	}
	at := metav1.NewTime(r.At)
	for i, t := range targets {
		ns := t.Namespace
		if ns == "" {
			ns = metav1.NamespaceDefault
		}
		ann := map[string]string{
			mlremediate.AnnotationRemediation: r.Action.ID,
			AnnotationTransition:              r.Transition,
			AnnotationOccurrence:              r.OccurrenceID,
		}
		// The replayable copy rides the Lease's Event only.
		if i == 0 {
			ann[AnnotationReport] = string(body)
		}
		ev := &corev1.Event{
			ObjectMeta:          metav1.ObjectMeta{Name: eventName(r, t.Kind+"/"+t.Name), Namespace: ns, Annotations: ann},
			InvolvedObject:      t,
			Reason:              EventReason,
			Message:             msg,
			Type:                typ,
			Source:              corev1.EventSource{Component: EventSource},
			ReportingController: "forge.dev/" + EventSource,
			ReportingInstance:   EventSource,
			Action:              r.Action.Do,
			FirstTimestamp:      at,
			LastTimestamp:       at,
			Count:               1,
		}
		if _, err := rec.Kube.CoreV1().Events(ns).Create(ctx, ev, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("record %s on %s %s: %w", r.Key(), t.Kind, t.Name, err)
		}
	}
	return nil
}

// Replay reads back every report the executor recorded in its namespace
// that the cluster still holds, and nothing from any other namespace. Events
// expire (the API server's --event-ttl, one hour by default), so this is
// best effort: a report whose Event expired before it reached the control
// plane is lost.
func (rec Recorder) Replay(ctx context.Context) ([]Report, error) {
	if rec.Namespace == "" {
		return nil, errNoNamespace
	}
	var out []Report
	opts := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("reason", EventReason).String(), Limit: 500}
	for {
		l, err := rec.Kube.CoreV1().Events(rec.Namespace).List(ctx, opts)
		if err != nil {
			return out, fmt.Errorf("list %s events in %s: %w", EventReason, rec.Namespace, err)
		}
		for _, ev := range l.Items {
			if !rec.replayable(&ev) {
				continue
			}
			var r Report
			if json.Unmarshal([]byte(ev.Annotations[AnnotationReport]), &r) == nil && r.Action.ID != "" {
				out = append(out, r)
			}
		}
		if opts.Continue = l.Continue; opts.Continue == "" {
			break
		}
	}
	return out, nil
}

// replayable is an Event the executor wrote as a report's replayable copy:
// in its namespace, on its Lease, from its source.
func (rec Recorder) replayable(ev *corev1.Event) bool {
	o := ev.InvolvedObject
	return ev.Namespace == rec.Namespace && ev.Annotations[AnnotationReport] != "" && ev.Source.Component == EventSource &&
		o.Kind == "Lease" && o.Name == LeaseName && o.Namespace == rec.Namespace
}

// maxQueuedReports bounds the executor's report Buffer.
const maxQueuedReports = 1024

// Buffer holds reports not yet accepted by the control plane, bounded: past
// Max the oldest is dropped (it is still in its Event, for a later replay).
type Buffer struct {
	Max int

	mu      sync.Mutex
	pending []Report
	queued  map[string]bool
	dropped int
}

// Add queues a report unless one with its key is queued already.
func (b *Buffer) Add(r Report) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.queued == nil {
		b.queued = map[string]bool{}
	}
	if b.queued[r.Key()] {
		return
	}
	max := b.Max
	if max <= 0 {
		max = maxQueuedReports
	}
	for len(b.pending) >= max {
		delete(b.queued, b.pending[0].Key())
		b.pending = b.pending[1:]
		b.dropped++
	}
	b.pending = append(b.pending, r)
	b.queued[r.Key()] = true
}

// Peek returns up to n queued reports, oldest first.
func (b *Buffer) Peek(n int) []Report {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > len(b.pending) {
		n = len(b.pending)
	}
	return append([]Report(nil), b.pending[:n]...)
}

// Ack removes reports the control plane accepted.
func (b *Buffer) Ack(rs []Report) {
	b.mu.Lock()
	defer b.mu.Unlock()
	done := map[string]bool{}
	for _, r := range rs {
		done[r.Key()] = true
	}
	kept := b.pending[:0]
	for _, r := range b.pending {
		if done[r.Key()] {
			delete(b.queued, r.Key())
			continue
		}
		kept = append(kept, r)
	}
	b.pending = kept
}

// Len counts the queued reports.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Dropped counts the reports dropped past Max.
func (b *Buffer) Dropped() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// recentLocked turns applied reports into the planner's Recent: the budget
// and max_cordoned count from the local record over the sliding hour (§4.1),
// and only since a person last resumed a halt (R7: a resume restarts the
// count). A resume or a dump request changes nothing on the cluster, so it
// never counts. Hold e.mu.
func (e *Executor) recentLocked(now time.Time) []mlremediate.Recent {
	var out []mlremediate.Recent
	for _, r := range e.history {
		if r.Transition != TransitionApplied || now.Sub(r.At) > time.Hour || r.Action.Do == mlremediate.DoResume || r.Action.Do == mlremediate.DoDump {
			continue
		}
		if !e.resumedAt.IsZero() && !r.At.After(e.resumedAt) {
			continue
		}
		out = append(out, mlremediate.Recent{ID: r.Action.ID, Do: r.Action.Do, Subject: r.Action.Subject, At: r.At})
	}
	return out
}
