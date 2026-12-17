package mlremediate

import (
	"fmt"
	"testing"
	"time"
)

// The planner at fleet scale (docs/proposals/ml-remediation.md §6, "Scale"):
// a 500-node pool where a bad driver rollout makes 100 nodes look faulty at
// once is a page, not 100 cordons. The k3d+KWOK lane
// (TestE2ENightlyMLRemediationKWOKScale) proves the same against the
// executor; this proves the planner alone, in milliseconds.

const scaleNodes, scaleBad, scaleRuns = 500, 100, 200

// scaleFleet is scaleNodes nodes of pool h100, a one-pod run on each of the
// first scaleRuns, and the first scaleBad of them faulty (GPUProblem=True).
func scaleFleet() ([]Node, []Pod) {
	nodes := make([]Node, scaleNodes)
	var pods []Pod
	for i := range nodes {
		name := fmt.Sprintf("gpu-%03d", i)
		nodes[i] = gpuNode(name)
		if i < scaleBad {
			nodes[i].Conditions = append(nodes[i].Conditions, gpuProblem)
		}
		if i < scaleRuns {
			pods = append(pods, jobsetPod("research", fmt.Sprintf("run-%03d-0", i), name, fmt.Sprintf("js-%03d", i), fmt.Sprintf("run-%03d", i), "0"))
		}
	}
	return nodes, pods
}

func scalePolicy(budget int) Policy {
	p := DefaultPolicy(cluster)
	p.Mode, p.Namespaces = ModeAct, []string{"research"}
	p.MaxActionsPerHour = budget
	return p
}

// count tallies the plan's actions by "<do> <state>[:<suppression>]".
func count(r Result) map[string]int {
	out := map[string]int{}
	for _, a := range r.Actions {
		k := a.Do + " " + a.State
		if a.Suppression != "" {
			k += ":" + a.Suppression
		}
		out[k]++
	}
	return out
}

func TestPlanAtScaleHoldsMaxCordoned(t *testing.T) {
	nodes, pods := scaleFleet()
	start := time.Now()
	r := plan(t, scalePolicy(1000), nodes, pods)
	took := time.Since(start)
	// 10% of 500: 50 cordons. Every faulty node hosts a run, so each cordon
	// carries its run's replace and resume; the other 50 faulty nodes are
	// suppressed, and so are their runs' actions.
	want := map[string]int{
		"cordon_node proposed": 50, "replace proposed": 50, "resume proposed": 50,
		"cordon_node suppressed:max_cordoned": 50, "replace suppressed:cordon_suppressed": 50, "resume suppressed:cordon_suppressed": 50,
	}
	if got := count(r); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("plan of %d nodes with %d faulty:\n  got  %v\n  want %v", scaleNodes, scaleBad, got, want)
	}
	// The first 50 by name are the ones cordoned: the planner walks nodes in
	// name order, so which 50 is deterministic.
	for _, a := range r.Actions {
		if a.Do != DoCordonNode {
			continue
		}
		var i int
		if _, err := fmt.Sscanf(a.Subject.Name, "gpu-%03d", &i); err != nil {
			t.Fatal(err)
		}
		if (i < 50) != (a.State == StateProposed) {
			t.Errorf("%s is %s", a.Subject.Name, a.State)
		}
	}
	// Timing is diagnostic only: a CPU-starved runner must not fail a
	// deterministic plan (BenchmarkPlanAtScale measures it).
	t.Logf("planned %d nodes, %d pods, %d faulty in %s", scaleNodes, len(pods), scaleBad, took)
}

func TestPlanAtScaleCountsCordonsAlreadyTaken(t *testing.T) {
	// The executor's next plan, after it cordoned the first 50 within the
	// hour: those are done, and nothing more is cordoned.
	nodes, pods := scaleFleet()
	var recent []Recent
	for i := range 50 {
		nodes[i].Unschedulable = true
		nodes[i].Remediation = ActionID(cluster, TriggerGPUError, Subject{Kind: "Node", Name: nodes[i].Name}, "", 0, DoCordonNode)
		recent = append(recent, Recent{ID: nodes[i].Remediation, Do: DoCordonNode, Subject: Subject{Kind: "Node", Name: nodes[i].Name},
			At: now.Add(-10 * time.Minute)})
	}
	r := plan(t, scalePolicy(1000), nodes, pods, func(in *Input) { in.Recent = recent })
	if got := count(r)["cordon_node proposed"]; got != 0 {
		t.Fatalf("%d more cordons past max_cordoned:\n%v", got, count(r))
	}
	if got := count(r)["cordon_node suppressed:max_cordoned"]; got != 50 {
		t.Errorf("%d cordons suppressed for max_cordoned, want the 50 faulty nodes not yet cordoned: %v", got, count(r))
	}
}

func TestPlanAtScaleSpendsTheBudgetThenSuppresses(t *testing.T) {
	// A budget of 20 in the hour: 10 cordons and their replaces, then
	// everything else is suppressed for the budget (the executor halts).
	nodes, pods := scaleFleet()
	got := count(plan(t, scalePolicy(20), nodes, pods))
	if got["cordon_node proposed"] != 10 || got["replace proposed"] != 10 {
		t.Fatalf("budget 20 planned %v, want 10 cordons and 10 replaces", got)
	}
	if got["cordon_node suppressed:budget"] == 0 {
		t.Errorf("nothing suppressed for the budget: %v", got)
	}
	if got["cordon_node proposed"]+got["cordon_node suppressed:max_cordoned"]+got["cordon_node suppressed:budget"] != scaleBad {
		t.Errorf("not every faulty node was planned: %v", got)
	}
}

// BenchmarkPlanAtScale measures planning a 500-node fleet with 100 faulty
// nodes: go test -bench PlanAtScale ./pkg/mlremediate/.
func BenchmarkPlanAtScale(b *testing.B) {
	nodes, pods := scaleFleet()
	in := Input{Policy: scalePolicy(1000), Nodes: nodes, Pods: pods, Now: now}
	for b.Loop() {
		Plan(in)
	}
}
