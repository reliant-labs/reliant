package mlremediate

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// runRules maps a run trigger to the control-plane finding rules that fire
// it (docs/proposals/ml-remediation.md §2.3, slice 6).
var runRules = map[string][]string{
	TriggerHang:      {RuleRunStalled, RuleHangDetected},
	TriggerStraggler: {RuleStragglerRank},
}

// runSignal is the fresh findings of one run trigger about one subject: a
// run (hang) or one rank of a run (straggler).
type runSignal struct {
	runUID   string
	pod      string
	node     string
	findings []Finding
}

// planRuns plans the run triggers, hang and straggler. Unlike the node
// triggers they come only from control-plane findings, which name the run
// by its UID: the planner maps that to the run's pods of its current
// attempt, and a straggler to the rank's pod and node.
func (pl *planner) planRuns(res *Result) {
	p := pl.in.Policy
	maxAge := parseDuration(p.SignalMaxAge)
	for _, rule := range p.Rules {
		ids, ok := runRules[rule.On]
		if !ok {
			continue
		}
		for _, sig := range pl.runSignals(rule.On, ids, maxAge) {
			pl.planRunSignal(rule, sig, res)
		}
	}
}

func (pl *planner) runSignals(on string, ids []string, maxAge time.Duration) []runSignal {
	fs := slices.Clone(pl.in.Findings)
	sort.Slice(fs, func(i, j int) bool { return fs[i].ID < fs[j].ID })
	by := map[string]*runSignal{}
	var keys []string
	for _, f := range fs {
		if !slices.Contains(ids, f.RuleID) || f.RunUID == "" {
			continue
		}
		if pl.in.Now.Sub(f.ObservedAt) > maxAge {
			continue
		}
		key := f.RunUID
		if on == TriggerStraggler {
			key += "\x00" + f.Pod + "\x00" + f.Node
		}
		s := by[key]
		if s == nil {
			s = &runSignal{runUID: f.RunUID}
			if on == TriggerStraggler {
				s.pod, s.node = f.Pod, f.Node
			}
			by[key] = s
			keys = append(keys, key)
		}
		s.findings = append(s.findings, f)
	}
	sort.Strings(keys)
	out := make([]runSignal, 0, len(keys))
	for _, k := range keys {
		out = append(out, *by[k])
	}
	return out
}

// attemptPods returns a run's live pods of its current (highest) attempt,
// sorted by name, and the run; false when no pod of the run is live.
func (pl *planner) attemptPods(runUID string) (Run, []Pod, bool) {
	var run Run
	var pods []Pod
	for _, pod := range pl.in.Pods {
		if pod.Phase == "Succeeded" || pod.Phase == "Failed" {
			continue
		}
		r, ok := runOf(pod)
		if !ok || r.UID != runUID {
			continue
		}
		switch {
		case len(pods) == 0 || r.Attempt > run.Attempt:
			run, pods = r, []Pod{pod}
		case r.Attempt == run.Attempt:
			pods = append(pods, pod)
		}
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	return run, pods, len(pods) > 0
}

// podRefs are the [PodRef]s of pods, in order: a run action carries each
// pod as the plan saw it (its UID too), so the executor acts on no other.
func podRefs(pods []Pod) []PodRef {
	out := make([]PodRef, len(pods))
	for i, p := range pods {
		out[i] = PodRefOf(p)
	}
	return out
}

func (pl *planner) planRunSignal(rule Rule, sig runSignal, res *Result) {
	run, pods, ok := pl.attemptPods(sig.runUID)
	if !ok {
		res.Notes = append(res.Notes, fmt.Sprintf("%s: run %s has no live pods: nothing to act on (%s)", rule.On, sig.runUID, strings.Join(findingEvidence(sig.findings), "; ")))
		return
	}
	// Each finding is judged against the current attempt on its own: one
	// that began before the attempt started is about an earlier attempt and
	// is dropped, so a stale finding never suppresses a fresh one beside it.
	findings := sig.findings
	if started := attemptStart(pods); !started.IsZero() {
		findings = slices.DeleteFunc(slices.Clone(findings), func(f Finding) bool { return f.held().Before(started) })
		if len(findings) == 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("%s on run %s/%s began before its attempt %d started: about an earlier attempt, not planned", rule.On, run.Namespace, run.Name, run.Attempt))
			return
		}
	}
	evidence := findingEvidence(findings)
	since := findings[0].held()
	for _, f := range findings[1:] {
		if s := f.held(); s.Before(since) {
			since = s
		}
	}
	if ok, why := pl.selected(run); !ok {
		res.NotSelected = append(res.NotSelected, NotSelected{Run: run, Node: sig.node, Reason: why})
		return
	}
	if after := parseDuration(rule.After); after > 0 && pl.in.Now.Sub(since) < after {
		res.Notes = append(res.Notes, fmt.Sprintf("%s on run %s/%s has not held for %s (after): not yet planned", rule.On, run.Namespace, run.Name, rule.After))
		return
	}
	if rule.On == TriggerHang {
		subject := Subject{Kind: run.Kind, Name: run.Name, Namespace: run.Namespace, UID: run.UID}
		reason := fmt.Sprintf("hang of run %s/%s (attempt %d): %s", run.Namespace, run.Name, run.Attempt, strings.Join(evidence, "; "))
		for _, do := range rule.Do {
			r := run
			a := pl.action(rule, do, subject, &r, podRefs(pods), reason, evidence)
			if pl.done[actionKey(a)] {
				continue
			}
			if do == DoRestartWorkers {
				pl.spend(&a)
			}
			pl.emit(res, a)
		}
		return
	}
	pl.planStraggler(rule, sig, run, pods, evidence, res)
}

// planStraggler plans a straggler: the rank's node is the subject; cordon
// it, replace the run's pods on it (the gang restarts elsewhere), and
// restart or dump the whole attempt when the rule says so. A replace always
// follows a cordon of the node: one the rule does not list is planned
// anyway, through the same guards (max_cordoned, the last schedulable
// node), since the gang's pods would otherwise be rescheduled straight
// back onto the slow node, and the executor never cordons on its own.
func (pl *planner) planStraggler(rule Rule, sig runSignal, run Run, pods []Pod, evidence []string, res *Result) {
	node := sig.node
	for _, p := range pods {
		if p.Name == sig.pod && p.Node != "" {
			node = p.Node // the cluster is authoritative over the finding
		}
	}
	if node == "" {
		res.Notes = append(res.Notes, fmt.Sprintf("straggler in run %s/%s names no node or live pod: nothing to act on", run.Namespace, run.Name))
		return
	}
	var onNode []PodRef
	for _, p := range pods {
		if p.Node == node {
			onNode = append(onNode, PodRefOf(p))
		}
	}
	subject := Subject{Kind: "Node", Name: node}
	reason := fmt.Sprintf("straggler in run %s/%s (attempt %d) on node %s: %s", run.Namespace, run.Name, run.Attempt, node, strings.Join(evidence, "; "))
	dos := rule.Do
	if slices.Contains(dos, DoReplace) && !slices.Contains(dos, DoCordonNode) {
		dos = append([]string{DoCordonNode}, dos...)
	}
	cordonSuppressed := ""
	for _, do := range dos {
		r := run
		var a Action
		switch do {
		case DoCordonNode:
			n, known := pl.node(node)
			if !known || n.Unschedulable {
				continue
			}
			a = pl.action(rule, do, subject, nil, nil, reason, evidence)
			if pl.done[actionKey(a)] {
				continue
			}
			cordonSuppressed = pl.guardCordon(n, &a)
		case DoReplace:
			a = pl.action(rule, do, subject, &r, onNode, reason, evidence)
		default:
			a = pl.action(rule, do, subject, &r, podRefs(pods), reason, evidence)
		}
		if pl.done[actionKey(a)] {
			continue
		}
		if do != DoCordonNode {
			if cordonSuppressed != "" && (do == DoReplace || do == DoRestartWorkers) {
				a.State, a.Suppression = StateSuppressed, SuppressedCordonSuppressed
				a.Reason += "; the cordon of " + node + " is suppressed (" + cordonSuppressed + "), so its pods would be rescheduled back onto it"
			} else if do == DoReplace || do == DoRestartWorkers {
				pl.spend(&a)
			}
		}
		pl.emit(res, a)
	}
}

func (pl *planner) node(name string) (Node, bool) {
	for _, n := range pl.nodes {
		if n.Name == name {
			return n, true
		}
	}
	return Node{}, false
}

// held is when the finding's condition began.
func (f Finding) held() time.Time {
	if !f.Since.IsZero() && f.Since.Before(f.ObservedAt) {
		return f.Since
	}
	return f.ObservedAt
}

// attemptStart is when the attempt's last pod was created (the attempt is
// up from then); zero when a pod's creation is unknown.
func attemptStart(pods []Pod) time.Time {
	var t time.Time
	for _, p := range pods {
		if p.Created.IsZero() {
			return time.Time{}
		}
		if p.Created.After(t) {
			t = p.Created
		}
	}
	return t
}

// findingEvidence is one line per finding: its id, rule and time, and the
// rank, pod and node it names.
func findingEvidence(fs []Finding) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		ev := fmt.Sprintf("finding %s (%s) observed %s", f.ID, f.RuleID, f.ObservedAt.UTC().Format(time.RFC3339))
		if f.Pod != "" {
			ev += fmt.Sprintf(": rank %d, pod %s", f.Rank, f.Pod)
		}
		if f.Node != "" {
			ev += " on node " + f.Node
		}
		out = append(out, ev)
	}
	return out
}
