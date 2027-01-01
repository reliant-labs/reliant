package mlremediate

import (
	"slices"
	"strings"
	"testing"
)

// What a plan prints is what CommandsFor builds from the action's other
// fields, for every action there is; a host that received the action builds
// the same.
func TestCommandsForBuildsWhatThePlanPrints(t *testing.T) {
	run := &Run{UID: "js-1", Name: "train", Namespace: "research", Kind: "JobSet", Attempt: 2}
	job := &Run{UID: "job-1", Name: "single", Namespace: "research", Kind: "Job"}
	pods := []string{"train-0", "train-1"}
	rewind := &Rewind{Checkpoint: ckpt("2", 200), SpikeStep: 250, SkipData: true, FromAttempt: 3}
	const k = "kubectl --context gke_acme_h100 "
	for name, tc := range map[string]struct {
		a    Action
		want []string
	}{
		"cordon": {Action{ID: "a1", Do: DoCordonNode, Subject: Subject{Kind: "Node", Name: "gpu-a.internal"}},
			[]string{k + "cordon gpu-a.internal", k + "annotate node gpu-a.internal forge.dev/remediation=a1 --overwrite"}},
		"replace":         {Action{ID: "a1", Do: DoReplace, Run: run, Pods: pods}, []string{k + "-n research delete pod train-0 train-1 --grace-period=30 --wait=false"}},
		"restart workers": {Action{ID: "a1", Do: DoRestartWorkers, Run: run, Pods: pods}, []string{k + "-n research delete pod train-0 train-1 --grace-period=30 --wait=false"}},
		"resume":          {Action{ID: "a1", Do: DoResume, Run: run}, []string{k + "-n research get pods -l jobset.sigs.k8s.io/jobset-uid=js-1 -L jobset.sigs.k8s.io/restart-attempt"}},
		"resume a Job":    {Action{ID: "a1", Do: DoResume, Run: job}, []string{k + "-n research get pods -l batch.kubernetes.io/controller-uid=job-1 -L jobset.sigs.k8s.io/restart-attempt"}},
		"dump":            {Action{ID: "a1", Do: DoDump, Run: run}, []string{k + "-n research get events --field-selector reason=ForgeRemediation"}},
		"rewind": {Action{ID: "a1", Do: DoRewind, Run: run, Rewind: rewind}, []string{
			k + "-n research create configmap forge-rewind-train --from-literal=FORGE_RESUME_ATTEMPT=4" +
				" --from-literal=FORGE_RESUME_FROM=/ckpt/run/attempt-1/step-2/manifest.json --from-literal=FORGE_REWIND_ACTION=a1" +
				" --from-literal=FORGE_SKIP_DATA=200:250 --dry-run=client -o yaml | " + k + "apply -f -",
			k + "-n research delete pod -l jobset.sigs.k8s.io/jobset-uid=js-1,jobset.sigs.k8s.io/restart-attempt=2 --grace-period=30 --wait=false"}},
	} {
		tc.a.Commands = []string{"what it was sent"}
		if got := CommandsFor(cluster, tc.a); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
}

// An action nobody should run anything for has no commands: one this package
// does not know, and one whose fields no Kubernetes object could hold.
func TestCommandsForIsEmptyForWhatItCannotVouchFor(t *testing.T) {
	good := func() Action {
		return Action{ID: "a1", Subject: Subject{Kind: "Node", Name: "gpu-a"}, Pods: []string{"train-0"},
			Run:    &Run{UID: "js-1", Name: "train", Namespace: "research", Kind: "JobSet", Attempt: 1},
			Rewind: &Rewind{Checkpoint: ckpt("2", 200), SpikeStep: 250, FromAttempt: 2}}
	}
	all := []string{DoCordonNode, DoReplace, DoRestartWorkers, DoResume, DoDump, DoRewind}
	onRuns := all[1:]
	for _, do := range all {
		a := good()
		a.Do = do
		if len(CommandsFor(cluster, a)) == 0 {
			t.Fatalf("%s has no commands with every field in order", do)
		}
	}
	for name, tc := range map[string]struct {
		dos     []string
		cluster string
		change  func(*Action)
	}{
		"an unknown action":              {[]string{"", "drain_node"}, cluster, func(*Action) {}},
		"no cluster":                     {all, "", func(*Action) {}},
		"a control character in cluster": {all, "prod\x1b[2K", func(*Action) {}},
		"no id":                          {all, cluster, func(a *Action) { a.ID = "" }},
		"an id with a space":             {all, cluster, func(a *Action) { a.ID = "a1 b" }},
		"a node that is a flag":          {[]string{DoCordonNode}, cluster, func(a *Action) { a.Subject.Name = "--all" }},
		"a node with a separator":        {[]string{DoCordonNode}, cluster, func(a *Action) { a.Subject.Name = "gpu-a;id" }},
		"no run":                         {onRuns, cluster, func(a *Action) { a.Run = nil }},
		"a namespace that is a flag":     {onRuns, cluster, func(a *Action) { a.Run.Namespace = "-A" }},
		"a run UID with a line break":    {onRuns, cluster, func(a *Action) { a.Run.UID = "js-1\nid" }},
		"no pods":                        {[]string{DoReplace, DoRestartWorkers}, cluster, func(a *Action) { a.Pods = nil }},
		"a pod that is a flag":           {[]string{DoReplace, DoRestartWorkers}, cluster, func(a *Action) { a.Pods = []string{"train-0", "--all"} }},
		"a run name with a quote":        {[]string{DoRewind}, cluster, func(a *Action) { a.Run.Name = "train'" }},
		"no rewind":                      {[]string{DoRewind}, cluster, func(a *Action) { a.Rewind = nil }},
		"a checkpoint that is no file":   {[]string{DoRewind}, cluster, func(a *Action) { a.Rewind.Checkpoint.URI = "s3://b/m.json" }},
		"a line break in the checkpoint": {[]string{DoRewind}, cluster, func(a *Action) { a.Rewind.Checkpoint.URI = "file:///ckpt/%0Aid" }},
	} {
		for _, do := range tc.dos {
			a := good()
			a.Do = do
			tc.change(&a)
			if got := CommandsFor(tc.cluster, a); got == nil || len(got) != 0 {
				t.Errorf("%s, %s: %q, want an empty list", name, do, got)
			}
		}
	}
	a := good()
	a.Do, a.Rewind.Checkpoint.URI = DoRewind, "file:///ckpt/it's%20$(id)/m.json"
	if got := CommandsFor(cluster, a); len(got) != 2 || !strings.Contains(got[0], `'FORGE_RESUME_FROM=/ckpt/it'\''s $(id)/m.json'`) {
		t.Errorf("a path the shell would read is not quoted: %q", got)
	}
}
