package mlremediate

import (
	"strings"
	"testing"
	"time"
)

func runPolicy(rules ...Rule) Policy {
	p := DefaultPolicy(cluster)
	p.Rules = rules
	return p
}

// gang is a two-rank JobSet run js-1 at attempt 1 on gpu-a and gpu-b, with
// one stale pod of attempt 0 still terminating on gpu-c.
func gang() []Pod {
	return []Pod{
		jobsetPod("research", "train-0", "gpu-a", "js-1", "train", "1"),
		jobsetPod("research", "train-1", "gpu-b", "js-1", "train", "1"),
		jobsetPod("research", "train-old", "gpu-c", "js-1", "train", "0"),
	}
}

func stalled(id string, age time.Duration) Finding {
	return Finding{ID: id, RuleID: RuleRunStalled, RunUID: "js-1", ObservedAt: now.Add(-age)}
}

func straggling(id, pod, node string, rank int, age time.Duration) Finding {
	return Finding{ID: id, RuleID: RuleStragglerRank, RunUID: "js-1", Rank: rank, Pod: pod, Node: node, ObservedAt: now.Add(-age)}
}

func withSince(f Finding, ago time.Duration) Finding {
	f.Since = now.Add(-ago)
	return f
}

func withFindings(fs ...Finding) func(*Input) { return func(in *Input) { in.Findings = fs } }

func TestPlanHang(t *testing.T) {
	hang := Rule{On: TriggerHang, Do: []string{DoDump, DoRestartWorkers, DoResume}}
	cases := []struct {
		name string
		rule Rule
		fs   []Finding
		pods []Pod
		want []string
		note string
	}{
		{name: "no finding", rule: hang},
		{name: "run-stalled", rule: hang, fs: []Finding{stalled("f1", time.Minute)},
			want: []string{"dump train train proposed", "restart_workers train train proposed", "resume train train proposed"}},
		{name: "hang-detected (heartbeat)", rule: hang,
			fs:   []Finding{{ID: "h1", RuleID: RuleHangDetected, RunUID: "js-1", Rank: 1, Pod: "train-1", ObservedAt: now.Add(-time.Minute)}},
			want: []string{"dump train train proposed", "restart_workers train train proposed", "resume train train proposed"}},
		{name: "two findings, one run: one set of actions", rule: hang,
			fs:   []Finding{stalled("f1", time.Minute), {ID: "h1", RuleID: RuleHangDetected, RunUID: "js-1", ObservedAt: now}},
			want: []string{"dump train train proposed", "restart_workers train train proposed", "resume train train proposed"}},
		{name: "stale finding", rule: hang, fs: []Finding{stalled("f1", time.Hour)}},
		{name: "a node finding is not a hang", rule: hang, fs: []Finding{{ID: "x", RuleID: RuleRunStalled, Node: "gpu-a", ObservedAt: now}}},
		{name: "a gpu finding is not a hang", rule: hang, fs: []Finding{{ID: "x", RuleID: "xid-drain-node", RunUID: "js-1", ObservedAt: now}}},
		{name: "after not held", rule: Rule{On: TriggerHang, Do: []string{DoRestartWorkers}, After: "5m"},
			fs: []Finding{stalled("f1", time.Minute)}, note: "has not held for 5m"},
		{name: "after held (earliest finding counts)", rule: Rule{On: TriggerHang, Do: []string{DoRestartWorkers}, After: "5m"},
			fs: []Finding{stalled("f1", time.Minute), withSince(stalled("f0", time.Minute), 6*time.Minute)}, want: []string{"restart_workers train train proposed"}},
		{name: "run gone", rule: hang, fs: []Finding{stalled("f1", time.Minute)}, pods: []Pod{}, note: "has no live pods"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pods := c.pods
			if pods == nil {
				pods = gang()
			}
			r := plan(t, runPolicy(c.rule), pool(3), pods, withFindings(c.fs...))
			wantActions(t, r, c.want...)
			if c.note != "" && !strings.Contains(strings.Join(r.Notes, "\n"), c.note) {
				t.Fatalf("notes %v, want %q", r.Notes, c.note)
			}
		})
	}
}

func TestPlanHangActsOnTheCurrentAttempt(t *testing.T) {
	r := plan(t, runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}}), pool(3), gang(), withFindings(stalled("f1", time.Minute)))
	a := r.Actions[0]
	if strings.Join(a.Pods, ",") != "train-0,train-1" {
		t.Fatalf("pods = %v, want the attempt-1 pods only", a.Pods)
	}
	if a.Run == nil || a.Run.Attempt != 1 || a.Subject.Kind != "JobSet" || a.Subject.UID != "js-1" || a.Subject.Namespace != "research" {
		t.Fatalf("action = %+v run %+v", a, a.Run)
	}
	if len(a.Needs) != 1 || a.Needs[0] != "delete pods -n research" || !strings.Contains(a.Commands[0], "delete pod train-0 train-1") {
		t.Fatalf("needs %v commands %v", a.Needs, a.Commands)
	}
	if want := ActionID(cluster, TriggerHang, a.Subject, "js-1", 1, DoRestartWorkers); a.ID != want {
		t.Fatalf("id %s, want %s", a.ID, want)
	}
	// The next attempt is a new action: a second hang restarts again.
	pods := gang()
	for i := range pods {
		pods[i].Labels[LabelRestartAttempt] = "2"
	}
	r2 := plan(t, runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}}), pool(3), pods, withFindings(stalled("f2", time.Minute)))
	if r2.Actions[0].ID == a.ID {
		t.Fatal("attempt 2's restart reused attempt 1's id")
	}
}

func TestPlanHangBudgetAndSelection(t *testing.T) {
	p := runPolicy(Rule{On: TriggerHang, Do: []string{DoDump, DoRestartWorkers}})
	p.MaxActionsPerHour = 1
	r := plan(t, p, pool(3), gang(), withFindings(stalled("f1", time.Minute)), func(in *Input) {
		in.Recent = []Recent{{ID: "old", Do: DoReplace, At: now.Add(-10 * time.Minute)}}
	})
	// dump changes nothing on the cluster: never budgeted.
	wantActions(t, r, "dump train train proposed", "restart_workers train train suppressed:budget")

	p = runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}})
	p.Namespaces = []string{"prod"}
	r = plan(t, p, pool(3), gang(), withFindings(stalled("f1", time.Minute)))
	wantActions(t, r)
	if len(r.NotSelected) != 1 || r.NotSelected[0].Run.UID != "js-1" {
		t.Fatalf("not selected = %+v", r.NotSelected)
	}
}

// A finding that began before the current attempt's pods were created is
// about an earlier attempt: a restart already happened, so nothing is
// planned (the control plane keeps serving the finding until it
// re-evaluates).
func TestPlanRunFindingOfAnEarlierAttempt(t *testing.T) {
	pods := gang()
	for i := range pods {
		pods[i].Created = now.Add(-30 * time.Second)
	}
	p := runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}})
	r := plan(t, p, pool(3), pods, withFindings(withSince(stalled("f1", 0), time.Minute)))
	wantActions(t, r)
	if !strings.Contains(strings.Join(r.Notes, "\n"), "earlier attempt") {
		t.Fatalf("notes %v", r.Notes)
	}
	r = plan(t, p, pool(3), pods, withFindings(withSince(stalled("f1", 0), 10*time.Second)))
	wantActions(t, r, "restart_workers train train proposed")
}

// [B3] A stale finding of an earlier attempt never suppresses a fresh one
// of the current attempt beside it: each is judged on its own, and only the
// current attempt's finding is evidence and sets since.
func TestPlanRunMixedOldAndCurrentFindings(t *testing.T) {
	pods := gang()
	for i := range pods {
		pods[i].Created = now.Add(-30 * time.Second)
	}
	p := runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}})
	old := withSince(stalled("f-old", 0), time.Minute)
	fresh := Finding{ID: "f-new", RuleID: RuleHangDetected, RunUID: "js-1", ObservedAt: now.Add(-10 * time.Second)}
	r := plan(t, p, pool(3), pods, withFindings(old, fresh))
	wantActions(t, r, "restart_workers train train proposed")
	if ev := strings.Join(r.Actions[0].Evidence, "\n"); strings.Contains(ev, "f-old") || !strings.Contains(ev, "f-new") {
		t.Fatalf("evidence %q: want only the current attempt's finding", ev)
	}
	// With an after the fresh finding has not held yet: the old one's
	// earlier since does not make it eligible.
	p.Rules[0].After = "1m"
	r = plan(t, p, pool(3), pods, withFindings(old, fresh))
	wantActions(t, r)
}

func TestPlanStraggler(t *testing.T) {
	cases := []struct {
		name  string
		rule  Rule
		fs    []Finding
		nodes func([]Node)
		want  []string
	}{
		{name: "replace implies the node's cordon", rule: Rule{On: TriggerStraggler, Do: []string{DoReplace, DoResume}},
			fs:   []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)},
			want: []string{"cordon_node gpu-b proposed", "replace gpu-b train proposed", "resume gpu-b train proposed"}},
		{name: "cordon, replace, resume", rule: Rule{On: TriggerStraggler, Do: []string{DoCordonNode, DoReplace, DoResume}},
			fs:   []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)},
			want: []string{"cordon_node gpu-b proposed", "replace gpu-b train proposed", "resume gpu-b train proposed"}},
		{name: "the pod's node wins over the finding's", rule: Rule{On: TriggerStraggler, Do: []string{DoReplace}},
			fs:   []Finding{straggling("s1", "train-1", "gpu-c", 1, time.Minute)},
			want: []string{"cordon_node gpu-b proposed", "replace gpu-b train proposed"}},
		{name: "after not held", rule: Rule{On: TriggerStraggler, Do: []string{DoReplace}, After: "15m"},
			fs: []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)}},
		{name: "after held", rule: Rule{On: TriggerStraggler, Do: []string{DoReplace}, After: "15m"},
			fs:   []Finding{withSince(straggling("s1", "train-1", "gpu-b", 1, time.Minute), 16*time.Minute)},
			want: []string{"cordon_node gpu-b proposed", "replace gpu-b train proposed"}},
		{name: "already cordoned: no second cordon", rule: Rule{On: TriggerStraggler, Do: []string{DoCordonNode, DoReplace}},
			fs: []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)}, nodes: func(ns []Node) { ns[1].Unschedulable = true },
			want: []string{"replace gpu-b train proposed"}},
		{name: "last schedulable node: cordon and replace held", rule: Rule{On: TriggerStraggler, Do: []string{DoCordonNode, DoReplace}},
			fs: []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)}, nodes: func(ns []Node) { ns[0].Unschedulable, ns[2].Unschedulable = true, true },
			want: []string{"cordon_node gpu-b suppressed:last_schedulable_node", "replace gpu-b train suppressed:cordon_suppressed"}},
		{name: "an implied cordon is guarded too", rule: Rule{On: TriggerStraggler, Do: []string{DoReplace}},
			fs: []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute)}, nodes: func(ns []Node) { ns[0].Unschedulable, ns[2].Unschedulable = true, true },
			want: []string{"cordon_node gpu-b suppressed:last_schedulable_node", "replace gpu-b train suppressed:cordon_suppressed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nodes := pool(3)
			if c.nodes != nil {
				c.nodes(nodes)
			}
			p := runPolicy(c.rule)
			p.MaxCordoned = "3"
			r := plan(t, p, nodes, gang(), withFindings(c.fs...))
			wantActions(t, r, c.want...)
			for _, a := range r.Actions {
				if a.Do == DoReplace && strings.Join(a.Pods, ",") != "train-1" {
					t.Fatalf("replace pods = %v, want the straggler's", a.Pods)
				}
			}
		})
	}
}

func TestPlanRunTriggersAreDeterministic(t *testing.T) {
	p := runPolicy(Rule{On: TriggerHang, Do: []string{DoRestartWorkers}}, Rule{On: TriggerStraggler, Do: []string{DoReplace}})
	fs := []Finding{straggling("s1", "train-1", "gpu-b", 1, time.Minute), stalled("f1", time.Minute)}
	a := plan(t, p, pool(3), gang(), withFindings(fs...))
	b := plan(t, p, pool(3), gang(), withFindings(fs[1], fs[0]))
	if strings.Join(summary(a), "|") != strings.Join(summary(b), "|") || a.Actions[0].ID != b.Actions[0].ID {
		t.Fatalf("order changed the plan: %v vs %v", summary(a), summary(b))
	}
}
