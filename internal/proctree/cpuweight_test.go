// Copyright (c) 2026 Reliant Labs

package proctree

import (
	"strings"
	"testing"
)

// Rules name a run by its root workflow or its trigger activation; a
// trigger's rule wins over its workflow's, a later rule for the same run
// replaces an earlier one, and a run no rule names keeps the kernel's weight
// (0: nothing written).
func TestCPUWeightsFor(t *testing.T) {
	w, errs := ParseCPUWeights([]string{
		"workflow:pr=300",
		" workflow:rc-train = 800 ",
		"trigger:trg-urgent=900",
		"workflow:pr=600",
		"",
	})
	if len(errs) != 0 {
		t.Fatalf("errors parsing valid rules: %v", errs)
	}
	for _, c := range []struct {
		name  string
		owner Owner
		want  int
	}{
		{"workflow rule", Owner{Workflow: "pr"}, 600},
		{"another workflow", Owner{Workflow: "rc-train", TriggerID: "trg-other"}, 800},
		{"trigger over workflow", Owner{Workflow: "pr", TriggerID: "trg-urgent"}, 900},
		{"trigger alone", Owner{TriggerID: "trg-urgent"}, 900},
		{"unnamed workflow", Owner{Workflow: "agent"}, 0},
		{"no origin", Owner{ChatID: "chat-1"}, 0},
	} {
		if got := w.For(c.owner); got != c.want {
			t.Errorf("%s: For(%+v) = %d, want %d", c.name, c.owner, got, c.want)
		}
	}
	if got, want := w.String(), "trigger:trg-urgent=900,workflow:pr=600,workflow:rc-train=800"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if w.Empty() {
		t.Error("Empty() with rules set")
	}
}

// A rule that does not parse is reported, naming the setting and the entry,
// and skipped; the rest apply.
func TestParseCPUWeightsSkipsBadRules(t *testing.T) {
	bad := []string{
		"pr=600",              // no kind
		"chat:abc=600",        // unknown kind
		"workflow:=600",       // no name
		"workflow:pr",         // no weight
		"workflow:pr=heavy",   // not a number
		"workflow:pr=0",       // below the kernel's range
		"workflow:pr=10001",   // above it
		"trigger:trg-1=-5",    // negative
		"workflow:pr=600=700", // not a number either
	}
	w, errs := ParseCPUWeights(append([]string{"workflow:rc-train=800"}, bad...))
	if len(errs) != len(bad) {
		t.Fatalf("%d errors for %d bad rules: %v", len(errs), len(bad), errs)
	}
	for i, err := range errs {
		if !strings.Contains(err.Error(), "RELIANT_COMMAND_CPU_WEIGHTS") || !strings.Contains(err.Error(), bad[i]) {
			t.Errorf("error for %q does not name the setting and the entry: %v", bad[i], err)
		}
	}
	if got := w.For(Owner{Workflow: "rc-train"}); got != 800 {
		t.Errorf("the good rule beside bad ones: For = %d, want 800", got)
	}
	if got := w.For(Owner{Workflow: "pr"}); got != 0 {
		t.Errorf("a bad rule applied: For = %d, want 0", got)
	}
}

// No rules: every command keeps the kernel's weight and the startup line says
// nothing about weights.
func TestCPUWeightsEmpty(t *testing.T) {
	w, errs := ParseCPUWeights(nil)
	if len(errs) != 0 || !w.Empty() || w.String() != "" || w.For(Owner{Workflow: "pr", TriggerID: "t"}) != 0 {
		t.Fatalf("empty weights: errs %v, Empty %v, String %q", errs, w.Empty(), w.String())
	}
	l := &Limiter{commands: "/sys/fs/cgroup/daemon/commands", size: Size(4, 1000, 0)}
	if strings.Contains(l.String(), "cpu.weight") {
		t.Errorf("startup line names weights with none set: %s", l.String())
	}
	l.weights, _ = ParseCPUWeights([]string{"workflow:pr=600"})
	if !strings.Contains(l.String(), "cpu.weight by run: workflow:pr=600") {
		t.Errorf("startup line does not name the weights: %s", l.String())
	}
}
