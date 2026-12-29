package mlremediate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

const cluster = "gke_acme_h100"

func gpuNode(name string, conds ...Condition) Node {
	return Node{Name: name, Labels: map[string]string{"cloud.google.com/gke-nodepool": "h100"},
		Conditions:          append([]Condition{{Type: "Ready", Status: "True"}}, conds...),
		AcceleratorResource: "nvidia.com/gpu", Capacity: 8, Allocatable: 8}
}

func jobsetPod(ns, name, node, uid, jsName, attempt string) Pod {
	return Pod{Namespace: ns, Name: name, UID: "pod-" + name, Node: node, Phase: "Running",
		Labels: map[string]string{LabelJobSetUID: uid, LabelJobSetName: jsName, LabelRestartAttempt: attempt}}
}

func pool(n int) []Node {
	var nodes []Node
	for i := range n {
		nodes = append(nodes, gpuNode("gpu-"+string(rune('a'+i))))
	}
	return nodes
}

var gpuProblem = Condition{Type: "GPUProblem", Status: "True", Reason: "XidCritical", Since: now.Add(-time.Minute)}

func plan(t *testing.T, p Policy, nodes []Node, pods []Pod, mut ...func(*Input)) Result {
	t.Helper()
	if err := p.Validate(); err != nil {
		t.Fatalf("policy invalid: %v", err)
	}
	in := Input{Policy: p, Now: now, Nodes: nodes, Pods: pods}
	for _, m := range mut {
		m(&in)
	}
	return Plan(in)
}

func summary(r Result) []string {
	var out []string
	for _, a := range r.Actions {
		s := a.Do + " " + a.Subject.Name
		if a.Run != nil {
			s += " " + a.Run.Name
		}
		s += " " + a.State
		if a.Suppression != "" {
			s += ":" + a.Suppression
		}
		out = append(out, s)
	}
	return out
}

func wantActions(t *testing.T, r Result, want ...string) {
	t.Helper()
	got := summary(r)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("actions:\n  got  %q\n  want %q\nnotes %v", got, want, r.Notes)
	}
}

func TestPlanTriggers(t *testing.T) {
	pods := []Pod{jobsetPod("research", "train-0", "gpu-a", "js-1", "train", "2")}
	cases := []struct {
		name string
		mut  func(n *Node)
		fs   []Finding
		want []string
	}{
		{name: "healthy", mut: func(*Node) {}},
		{name: "gpu condition", mut: func(n *Node) { n.Conditions = append(n.Conditions, gpuProblem) },
			want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "prefix condition", mut: func(n *Node) {
			n.Conditions = append(n.Conditions, Condition{Type: "NvidiaXid79", Status: "True"})
		}, want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "gpu condition false is fine", mut: func(n *Node) {
			n.Conditions = append(n.Conditions, Condition{Type: "GPUProblem", Status: "False"})
		}},
		{name: "eks hardware not ready", mut: func(n *Node) {
			n.Conditions = append(n.Conditions, Condition{Type: "AcceleratedHardwareReady", Status: "False"})
		}, want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "allocatable below capacity", mut: func(n *Node) { n.Allocatable = 7 },
			want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "fresh drain finding", mut: func(*Node) {},
			fs:   []Finding{{ID: "f1", RuleID: "xid-drain-node", Node: "gpu-a", ObservedAt: now.Add(-time.Minute)}},
			want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "rma and bad-accelerator findings", mut: func(*Node) {},
			fs: []Finding{
				{ID: "f1", RuleID: "xid-rma-candidate", Node: "gpu-a", ObservedAt: now},
				{ID: "f2", RuleID: "bad-accelerator", Node: "gpu-a", ObservedAt: now},
			},
			want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "stale finding", mut: func(*Node) {},
			fs: []Finding{{ID: "f1", RuleID: "xid-drain-node", Node: "gpu-a", ObservedAt: now.Add(-11 * time.Minute)}}},
		{name: "xid-app-fault never cordons", mut: func(*Node) {},
			fs: []Finding{{ID: "f1", RuleID: "xid-app-fault", Node: "gpu-a", ObservedAt: now}}},
		{name: "xid-reset-required never cordons", mut: func(*Node) {},
			fs: []Finding{{ID: "f1", RuleID: "xid-reset-required", Node: "gpu-a", ObservedAt: now}}},
		{name: "finding on a node not in the cluster", mut: func(*Node) {},
			fs: []Finding{{ID: "f1", RuleID: "xid-drain-node", Node: "gpu-z", ObservedAt: now}}},
		{name: "node lost", mut: func(n *Node) {
			n.Conditions[0] = Condition{Type: "Ready", Status: "Unknown", Since: now.Add(-time.Minute)}
		},
			want: []string{"replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "node not ready", mut: func(n *Node) { n.Conditions[0].Status = "False" },
			want: []string{"replace gpu-a train proposed", "resume gpu-a train proposed"}},
		{name: "lost and faulty: one replace", mut: func(n *Node) {
			n.Conditions[0].Status = "False"
			n.Conditions = append(n.Conditions, gpuProblem)
		}, want: []string{"cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nodes := pool(4)
			c.mut(&nodes[0])
			r := plan(t, DefaultPolicy(cluster), nodes, pods, func(in *Input) { in.Findings = c.fs })
			wantActions(t, r, c.want...)
		})
	}
}

func TestPlanAfter(t *testing.T) {
	p := DefaultPolicy(cluster)
	p.Rules = []Rule{{On: TriggerGPUError, Do: []string{DoCordonNode}, After: "5m"}}
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem) // since 1m
	r := plan(t, p, nodes, nil)
	wantActions(t, r)
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "has not held for 5m") {
		t.Errorf("notes = %v", r.Notes)
	}
	nodes[0].Conditions[1].Since = now.Add(-6 * time.Minute)
	wantActions(t, plan(t, p, nodes, nil), "cordon_node gpu-a proposed")
	// No since (allocatable): after cannot be proven to hold.
	nodes = pool(4)
	nodes[0].Allocatable = 0
	wantActions(t, plan(t, p, nodes, nil))
}

func TestPlanRunMapping(t *testing.T) {
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
	indexed := Pod{Namespace: "research", Name: "idx-0", Node: "gpu-a", Phase: "Running",
		Labels: map[string]string{LabelCompletionIdx: "0"},
		Owners: []Owner{{Kind: "Job", Name: "idx", UID: "job-1"}}}
	plain := Pod{Namespace: "research", Name: "web", Node: "gpu-a", Phase: "Running",
		Owners: []Owner{{Kind: "ReplicaSet", Name: "web-1", UID: "rs-1"}}}
	done := jobsetPod("research", "old-0", "gpu-a", "js-old", "old", "0")
	done.Phase = "Succeeded"
	pods := []Pod{
		jobsetPod("research", "b-0", "gpu-a", "js-b", "beta", "1"),
		jobsetPod("research", "b-1", "gpu-a", "js-b", "beta", "1"),
		jobsetPod("research", "a-0", "gpu-a", "js-a", "alpha", "3"),
		jobsetPod("research", "a-elsewhere", "gpu-b", "js-a", "alpha", "3"),
		indexed, plain, done,
	}
	r := plan(t, DefaultPolicy(cluster), nodes, pods)
	wantActions(t, r,
		"cordon_node gpu-a proposed",
		"replace gpu-a alpha proposed", "resume gpu-a alpha proposed",
		"replace gpu-a beta proposed", "resume gpu-a beta proposed",
		"replace gpu-a idx proposed", "resume gpu-a idx proposed")
	alpha, beta, idx := r.Actions[1], r.Actions[3], r.Actions[5]
	if alpha.Run.UID != "js-a" || alpha.Run.Attempt != 3 || alpha.Run.Kind != "JobSet" || strings.Join(alpha.Pods, ",") != "a-0" {
		t.Errorf("alpha = %+v pods %v", alpha.Run, alpha.Pods)
	}
	if strings.Join(beta.Pods, ",") != "b-0,b-1" {
		t.Errorf("beta pods = %v", beta.Pods)
	}
	if idx.Run.UID != "job-1" || idx.Run.Kind != "Job" {
		t.Errorf("indexed job run = %+v", idx.Run)
	}
	if !strings.Contains(r.Actions[6].Commands[0], "batch.kubernetes.io/controller-uid=job-1") {
		t.Errorf("indexed resume command = %v", r.Actions[6].Commands)
	}
}

func TestPlanSelection(t *testing.T) {
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
	inQueue := jobsetPod("research", "q-0", "gpu-a", "js-q", "queued", "0")
	inQueue.Labels[LabelQueueName] = "h100"
	pods := []Pod{
		jobsetPod("other", "o-0", "gpu-a", "js-o", "other", "0"),
		jobsetPod("research", "r-0", "gpu-a", "js-r", "noqueue", "0"),
		inQueue,
	}
	p := DefaultPolicy(cluster)
	p.Namespaces = []string{"research"}
	r := plan(t, p, nodes, pods)
	wantActions(t, r, "cordon_node gpu-a proposed",
		"replace gpu-a noqueue proposed", "resume gpu-a noqueue proposed",
		"replace gpu-a queued proposed", "resume gpu-a queued proposed")
	if len(r.NotSelected) != 1 || r.NotSelected[0].Run.Name != "other" || !strings.Contains(r.NotSelected[0].Reason, "namespace other") {
		t.Errorf("not selected = %+v", r.NotSelected)
	}
	p.Queues = []string{"h100"}
	r = plan(t, p, nodes, pods)
	wantActions(t, r, "cordon_node gpu-a proposed", "replace gpu-a queued proposed", "resume gpu-a queued proposed")
	if len(r.NotSelected) != 2 || !strings.Contains(r.NotSelected[1].Reason, "queue (none)") {
		t.Errorf("not selected = %+v", r.NotSelected)
	}
}

func TestPlanInvariants(t *testing.T) {
	pods := []Pod{jobsetPod("research", "t-0", "gpu-a", "js-1", "train", "0")}
	t.Run("last schedulable node", func(t *testing.T) {
		nodes := pool(2)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[1].Unschedulable = true
		p := DefaultPolicy(cluster)
		p.MaxCordoned = "100%"
		r := plan(t, p, nodes, pods)
		wantActions(t, r, "cordon_node gpu-a suppressed:last_schedulable_node",
			"replace gpu-a train suppressed:cordon_suppressed", "resume gpu-a train suppressed:cordon_suppressed")
	})
	t.Run("only node of its pool", func(t *testing.T) {
		nodes := pool(3)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[0].Labels = map[string]string{"karpenter.sh/nodepool": "solo"}
		r := plan(t, DefaultPolicy(cluster), nodes, nil)
		wantActions(t, r, "cordon_node gpu-a suppressed:last_schedulable_node")
		if r.Nodes[0].Pool != "solo" {
			t.Errorf("pool = %q", r.Nodes[0].Pool)
		}
	})
	t.Run("max_cordoned counts already unschedulable", func(t *testing.T) {
		nodes := pool(10) // 10% of 10 = 1
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[5].Unschedulable = true
		wantActions(t, plan(t, DefaultPolicy(cluster), nodes, nil), "cordon_node gpu-a suppressed:max_cordoned")
	})
	t.Run("max_cordoned counts recent cordons", func(t *testing.T) {
		nodes := pool(10)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		r := plan(t, DefaultPolicy(cluster), nodes, nil, func(in *Input) {
			in.Recent = []Recent{{ID: "x", Do: DoCordonNode, Subject: Subject{Kind: "Node", Name: "gpu-f"}, At: now.Add(-30 * time.Minute)}}
		})
		wantActions(t, r, "cordon_node gpu-a suppressed:max_cordoned")
	})
	t.Run("max_cordoned counts this plan's cordons; at least one", func(t *testing.T) {
		nodes := pool(4) // 10% of 4 = 0 → 1
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[1].Conditions = append(nodes[1].Conditions, gpuProblem)
		wantActions(t, plan(t, DefaultPolicy(cluster), nodes, nil),
			"cordon_node gpu-a proposed", "cordon_node gpu-b suppressed:max_cordoned")
	})
	t.Run("max_cordoned integer", func(t *testing.T) {
		nodes := pool(4)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[1].Conditions = append(nodes[1].Conditions, gpuProblem)
		p := DefaultPolicy(cluster)
		p.MaxCordoned = "2"
		wantActions(t, plan(t, p, nodes, nil), "cordon_node gpu-a proposed", "cordon_node gpu-b proposed")
	})
	t.Run("budget", func(t *testing.T) {
		nodes := pool(10)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		p := DefaultPolicy(cluster)
		p.MaxActionsPerHour = 2
		r := plan(t, p, nodes, pods, func(in *Input) {
			in.Recent = []Recent{
				{Do: DoReplace, At: now.Add(-10 * time.Minute)},
				{Do: DoReplace, At: now.Add(-2 * time.Hour)}, // outside the hour
			}
		})
		wantActions(t, r, "cordon_node gpu-a proposed", "replace gpu-a train suppressed:budget", "resume gpu-a train proposed")
	})
	t.Run("budget spent", func(t *testing.T) {
		nodes := pool(10)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		p := DefaultPolicy(cluster)
		p.MaxActionsPerHour = 1
		r := plan(t, p, nodes, pods, func(in *Input) { in.Recent = []Recent{{Do: DoReplace, At: now.Add(-time.Minute)}} })
		wantActions(t, r, "cordon_node gpu-a suppressed:budget",
			"replace gpu-a train suppressed:cordon_suppressed", "resume gpu-a train suppressed:cordon_suppressed")
		if !strings.Contains(r.Actions[0].Reason, "max_actions_per_hour 1") {
			t.Errorf("reason = %s", r.Actions[0].Reason)
		}
	})
	t.Run("budget 0 is propose only", func(t *testing.T) {
		nodes := pool(10)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		p := DefaultPolicy(cluster)
		p.MaxActionsPerHour = 0
		wantActions(t, plan(t, p, nodes, pods), "cordon_node gpu-a proposed", "replace gpu-a train proposed", "resume gpu-a train proposed")
	})
	t.Run("already cordoned by someone else", func(t *testing.T) {
		nodes := pool(10)
		nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
		nodes[0].Unschedulable = true
		r := plan(t, DefaultPolicy(cluster), nodes, pods)
		wantActions(t, r, "replace gpu-a train proposed", "resume gpu-a train proposed")
		if r.Nodes[0].CordonedBy != "someone else" {
			t.Errorf("cordoned_by = %q", r.Nodes[0].CordonedBy)
		}
		nodes[0].Remediation = "abc"
		if got := plan(t, DefaultPolicy(cluster), nodes, pods).Nodes[0].CordonedBy; got != "forge.dev/remediation abc" {
			t.Errorf("cordoned_by = %q", got)
		}
	})
}

func TestPlanModeOff(t *testing.T) {
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
	p := DefaultPolicy(cluster)
	p.Mode = ModeOff
	r := plan(t, p, nodes, nil)
	wantActions(t, r)
	if len(r.Notes) != 1 {
		t.Errorf("notes = %v", r.Notes)
	}
	p.Mode = ModeAct // act plans exactly as recommend
	if got := plan(t, p, nodes, nil); len(got.Actions) != 1 || got.Actions[0].State != StateProposed {
		t.Errorf("act: %v", summary(got))
	}
}

func TestPlanActionsAreDeterministic(t *testing.T) {
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
	pods := []Pod{jobsetPod("research", "t-0", "gpu-a", "js-1", "train", "4")}
	a := plan(t, DefaultPolicy(cluster), nodes, pods)
	// Same situation, input in another order.
	b := plan(t, DefaultPolicy(cluster), []Node{nodes[3], nodes[2], nodes[1], nodes[0]}, pods)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("not deterministic:\n%s\n%s", ja, jb)
	}
	want := ActionID(cluster, TriggerGPUError, Subject{Kind: "Node", Name: "gpu-a"}, "js-1", 4, DoReplace)
	if a.Actions[1].ID != want || len(want) != 32 {
		t.Errorf("replace id = %s, want %s", a.Actions[1].ID, want)
	}
	seen := map[string]bool{}
	for _, x := range a.Actions {
		if seen[x.ID] {
			t.Errorf("duplicate id %s", x.ID)
		}
		seen[x.ID] = true
	}
	// A new attempt is a new action.
	pods[0].Labels[LabelRestartAttempt] = "5"
	if c := plan(t, DefaultPolicy(cluster), nodes, pods); c.Actions[1].ID == want {
		t.Error("the next attempt kept the id")
	}
	// Pinned: the id is a v1 contract shared with the control plane.
	if got := ActionID("c", "gpu_error", Subject{Kind: "Node", Name: "n"}, "", 0, "cordon_node"); got != pinnedID {
		t.Errorf("ActionID changed: %s (was %s)", got, pinnedID)
	}
}

const pinnedID = "db1797b9c1b28d136dc82458dc3c8b8a"

func TestPlanCommandsAndNeeds(t *testing.T) {
	nodes := pool(4)
	nodes[0].Conditions = append(nodes[0].Conditions, gpuProblem)
	pods := []Pod{jobsetPod("research", "t-0", "gpu-a", "js-1", "train", "0")}
	r := plan(t, DefaultPolicy(cluster), nodes, pods)
	want := map[string][]string{
		DoCordonNode: {"patch nodes"},
		DoReplace:    {"delete pods -n research"},
		DoResume:     {"list pods -n research"},
	}
	for _, a := range r.Actions {
		if strings.Join(a.Needs, ",") != strings.Join(want[a.Do], ",") {
			t.Errorf("%s needs %v", a.Do, a.Needs)
		}
		for _, c := range a.Commands {
			if !strings.HasPrefix(c, "kubectl --context "+cluster+" ") {
				t.Errorf("%s command without --context: %s", a.Do, c)
			}
		}
	}
	if got := r.Actions[1].Commands[0]; got != "kubectl --context gke_acme_h100 -n research delete pod t-0 --grace-period=30 --wait=false" {
		t.Errorf("replace command = %s", got)
	}
	if got := shellQuote("a b'c"); got != `'a b'\''c'` {
		t.Errorf("shellQuote = %s", got)
	}
}

func lossSpikePolicy(skip bool) Policy {
	p := DefaultPolicy(cluster)
	p.Mode, p.Namespaces = ModeAct, []string{"research"}
	p.Rules = []Rule{{On: TriggerLossSpike, Do: []string{DoRewind}, SkipData: skip, Approve: true}}
	return p
}

func spike(uid string, step int64, cps ...Checkpoint) Finding {
	return Finding{ID: "f-" + uid, RuleID: RuleLossSpike, RunUID: uid, Step: step, ObservedAt: now.Add(-time.Minute), Checkpoints: cps}
}

func ckpt(id string, step int64) Checkpoint {
	return Checkpoint{ID: id, PhaseKey: "train", Step: step, Attempt: 1, URI: "file:///ckpt/run/attempt-1/step-" + id + "/manifest.json"}
}

func TestPlanLossSpikeRewindsToTheNewestFencedCheckpointBeforeTheSpike(t *testing.T) {
	pods := []Pod{jobsetPod("research", "train-0", "gpu-a", "js-1", "train", "2"), jobsetPod("research", "train-1", "gpu-b", "js-1", "train", "2")}
	r := plan(t, lossSpikePolicy(true), pool(2), pods, func(in *Input) {
		in.Findings = []Finding{spike("js-1", 250, ckpt("1", 100), ckpt("2", 200), ckpt("3", 300))}
	})
	wantActions(t, r, "rewind train train proposed")
	a := r.Actions[0]
	if a.Rewind == nil || a.Rewind.Checkpoint.ID != "2" || a.Rewind.SpikeStep != 250 || a.Rewind.FromAttempt != 3 || !a.Rewind.SkipData {
		t.Fatalf("rewind = %+v", a.Rewind)
	}
	if !a.Approve || a.Subject.Kind != "JobSet" || a.Subject.UID != "js-1" || strings.Join(a.Pods, ",") != "train-0,train-1" {
		t.Fatalf("action = %+v", a)
	}
	env := RewindEnv(a)
	if env[EnvResumeFrom] != "/ckpt/run/attempt-1/step-2/manifest.json" || env[EnvResumeAttempt] != "4" || env[EnvSkipData] != "200:250" || env[EnvRewindAction] != a.ID {
		t.Fatalf("env = %v", env)
	}
	if want := RewindActionID(cluster, a.Subject, "js-1", 250); a.ID != want {
		t.Fatalf("id = %s, want %s", a.ID, want)
	}
	// The attempt the rewind starts plans the same action, not a new rewind.
	pods[0].Labels[LabelRestartAttempt], pods[1].Labels[LabelRestartAttempt] = "3", "3"
	again := plan(t, lossSpikePolicy(true), pool(2), pods, func(in *Input) {
		in.Findings = []Finding{spike("js-1", 250, ckpt("1", 100), ckpt("2", 200), ckpt("3", 300))}
	})
	if again.Actions[0].ID != a.ID {
		t.Fatalf("the next attempt's rewind id = %s, want %s", again.Actions[0].ID, a.ID)
	}
	if len(a.Commands) != 2 || !strings.Contains(a.Commands[0], "forge-rewind-train") || !strings.Contains(a.Commands[1], "restart-attempt=2") {
		t.Fatalf("commands = %q", a.Commands)
	}
}

func TestPlanLossSpikeReadsTheLedgerAndHoldsBack(t *testing.T) {
	pods := []Pod{jobsetPod("research", "train-0", "gpu-a", "js-1", "train", "0")}
	ledger := func(in *Input) { in.Checkpoints = map[string][]Checkpoint{"js-1": {ckpt("9", 50), ckpt("10", 120)}} }

	// From the ledger's list when the finding carries none; no skip.
	r := plan(t, lossSpikePolicy(false), pool(2), pods, ledger, func(in *Input) { in.Findings = []Finding{spike("js-1", 130)} })
	wantActions(t, r, "rewind train train proposed")
	if a := r.Actions[0]; a.Rewind.Checkpoint.ID != "10" || a.Rewind.SkipData || RewindEnv(a)[EnvSkipData] != "" {
		t.Fatalf("rewind = %+v", a.Rewind)
	}
	// Two spikes of one run: rewind before the first.
	r = plan(t, lossSpikePolicy(false), pool(2), pods, ledger, func(in *Input) {
		in.Findings = []Finding{spike("js-1", 130), {ID: "f-0", RuleID: RuleLossSpike, RunUID: "js-1", Step: 60, ObservedAt: now}}
	})
	if r.Actions[0].Rewind.Checkpoint.ID != "9" {
		t.Fatalf("rewind = %+v", r.Actions[0].Rewind)
	}

	for name, mut := range map[string]func(*Input){
		"no checkpoint before the spike": func(in *Input) { in.Findings = []Finding{spike("js-1", 40)} },
		"stale finding": func(in *Input) {
			f := spike("js-1", 130)
			f.ObservedAt = now.Add(-time.Hour)
			in.Findings = []Finding{f}
		},
		"run not running": func(in *Input) { in.Findings = []Finding{spike("js-other", 130)} },
		"a node finding": func(in *Input) {
			in.Findings = []Finding{{ID: "f", RuleID: "xid-drain-node", Node: "gpu-a", ObservedAt: now}}
			in.Policy.Rules = lossSpikePolicy(false).Rules
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := plan(t, lossSpikePolicy(false), pool(2), pods, ledger, mut)
			wantActions(t, r)
		})
	}

	// No loss_spike rule: nothing.
	r = plan(t, DefaultPolicy(cluster), pool(2), pods, ledger, func(in *Input) { in.Findings = []Finding{spike("js-1", 130)} })
	wantActions(t, r)

	// Another namespace is not selected.
	other := []Pod{jobsetPod("prod", "train-0", "gpu-a", "js-1", "train", "0")}
	r = plan(t, lossSpikePolicy(false), pool(2), other, ledger, func(in *Input) { in.Findings = []Finding{spike("js-1", 130)} })
	if len(r.Actions) != 0 || len(r.NotSelected) != 1 {
		t.Fatalf("actions %v not selected %v", summary(r), r.NotSelected)
	}

	// The budget holds a rewind like any other action.
	p := lossSpikePolicy(false)
	p.MaxActionsPerHour = 1
	r = plan(t, p, pool(2), pods, ledger, func(in *Input) {
		in.Findings = []Finding{spike("js-1", 130)}
		in.Recent = []Recent{{ID: "x", Do: DoReplace, At: now.Add(-time.Minute)}}
	})
	wantActions(t, r, "rewind train train suppressed:budget")
}

// A run action carries each pod as the plan saw it (name, UID, owner Job,
// completion index), and ResumeFor rebuilds from a replace exactly the
// resume the plan pairs with it, so an executor can restore one after a
// restart.
func TestPlanPodRefsAndResumeFor(t *testing.T) {
	p := DefaultPolicy(cluster)
	w := jobsetPod("research", "train-w-1", "gpu-a", "js-1", "train", "2")
	w.Labels[LabelCompletionIdx] = "1"
	w.Owners = []Owner{{Kind: "Job", Name: "train-w", UID: "job-1"}}
	pods := []Pod{w, jobsetPod("research", "train-w-0", "gpu-a", "js-1", "train", "2")}
	r := plan(t, p, []Node{gpuNode("gpu-a", gpuProblem), gpuNode("gpu-b"), gpuNode("gpu-c")}, pods)
	byDo := map[string]Action{}
	for _, a := range r.Actions {
		byDo[a.Do] = a
	}
	rep, res := byDo[DoReplace], byDo[DoResume]
	want := []PodRef{{Name: "train-w-0", UID: "pod-train-w-0"}, {Name: "train-w-1", UID: "pod-train-w-1", Job: "train-w", Index: "1"}}
	gotRefs, _ := json.Marshal(rep.PodRefs)
	wantRefs, _ := json.Marshal(want)
	if string(gotRefs) != string(wantRefs) || strings.Join(rep.Pods, ",") != "train-w-0,train-w-1" {
		t.Errorf("replace pods %v refs %s, want %s", rep.Pods, gotRefs, wantRefs)
	}
	got, _ := json.Marshal(ResumeFor(cluster, rep))
	planned, _ := json.Marshal(res)
	if string(got) != string(planned) {
		t.Errorf("ResumeFor:\n  got  %s\n  want %s", got, planned)
	}
	if c, _ := json.Marshal(byDo[DoCordonNode]); !strings.Contains(string(c), `"pods":[],"pod_refs":[]`) {
		t.Errorf("a node action's pods are not empty lists: %s", c)
	}
}
