// Copyright (c) 2026 Reliant Labs

package proctree

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// CPUWeightsSetting names the daemon setting that sets the CPU weights
// (proto/reliant/config/v1/daemon_config.proto command_cpu_weights), for log
// lines and errors.
const CPUWeightsSetting = "command_cpu_weights (env RELIANT_COMMAND_CPU_WEIGHTS)"

// KernelCPUWeight is cgroup v2's default cpu.weight, the one every command
// whose run no rule names keeps.
const KernelCPUWeight = 100

// The bounds the kernel puts on cpu.weight.
const (
	minCPUWeight = 1
	maxCPUWeight = 10000
)

// What a CPU weight rule names a run by.
const (
	// RuleWorkflow names the chat's root workflow (Owner.Workflow).
	RuleWorkflow = "workflow"
	// RuleTrigger names the trigger activation that launched the chat
	// (Owner.TriggerID).
	RuleTrigger = "trigger"
)

// CPUWeightRule gives the commands of one run a cpu.weight: the commands of a
// chat whose root workflow is Name (Kind RuleWorkflow), or that the trigger
// activation Name launched (Kind RuleTrigger).
type CPUWeightRule struct {
	Kind   string
	Name   string
	Weight int
}

// CPUWeights is a machine's CPU priority for the runs its commands belong to.
// Every command the daemon starts in a cgroup of its own gets the weight of
// the most specific rule that names its run — a trigger's before a
// workflow's — and the kernel's 100 otherwise.
//
// Why. cpu.weight divides only the CPU that commands contend for: an idle
// machine still gives every command all it asks for. On a machine that is
// saturated, a command at 600 gets six times the CPU of a sibling at 100. A
// machine that runs both agents' chats and a review pipeline (ovh-build-1,
// 2026-12-01: 3x oversubscribed, PR checks running 1.9x slower than on an
// idle machine) can so let the pipeline's checks finish at near their
// uncontended speed while agents absorb the contention, and a pipeline
// machine can rank its release work above the pull requests it also checks.
// The weights are the machine's, not the workflow's, because which work
// outranks which is a property of the machine's mix: the same `pr` workflow
// is the priority on one machine and below the release train on another.
type CPUWeights struct {
	byWorkflow map[string]int
	byTrigger  map[string]int
}

// ParseCPUWeights reads rules of the form kind:name=weight (workflow:pr=600,
// trigger:<activation id>=800), one per entry. A rule that does not parse is
// reported in errs and skipped: a broken limiter must never stop work, so the
// caller logs the errors and runs with the rest. A later rule for the same
// run replaces an earlier one.
func ParseCPUWeights(entries []string) (w CPUWeights, errs []error) {
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		r, err := parseCPUWeightRule(entry)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		w.set(r)
	}
	return w, errs
}

func parseCPUWeightRule(entry string) (CPUWeightRule, error) {
	key, value, ok := strings.Cut(entry, "=")
	kind, name, okKind := strings.Cut(key, ":")
	kind, name = strings.TrimSpace(kind), strings.TrimSpace(name)
	if !ok || !okKind || name == "" || (kind != RuleWorkflow && kind != RuleTrigger) {
		return CPUWeightRule{}, fmt.Errorf("%s: %q is not workflow:<name>=<weight> or trigger:<id>=<weight>", CPUWeightsSetting, entry)
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < minCPUWeight || n > maxCPUWeight {
		return CPUWeightRule{}, fmt.Errorf("%s: %q: the weight must be a whole number from %d to %d (the kernel's default is %d)",
			CPUWeightsSetting, entry, minCPUWeight, maxCPUWeight, KernelCPUWeight)
	}
	return CPUWeightRule{Kind: kind, Name: name, Weight: n}, nil
}

func (w *CPUWeights) set(r CPUWeightRule) {
	m := &w.byWorkflow
	if r.Kind == RuleTrigger {
		m = &w.byTrigger
	}
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[r.Name] = r.Weight
}

// Empty reports whether no rule is set: every command keeps the kernel's
// weight.
func (w CPUWeights) Empty() bool { return len(w.byWorkflow) == 0 && len(w.byTrigger) == 0 }

// For is the cpu.weight of a command run for owner: its trigger's rule, else
// its workflow's, else 0 (the kernel's default, nothing written).
func (w CPUWeights) For(owner Owner) int {
	if owner.TriggerID != "" {
		if n, ok := w.byTrigger[owner.TriggerID]; ok {
			return n
		}
	}
	if owner.Workflow != "" {
		if n, ok := w.byWorkflow[owner.Workflow]; ok {
			return n
		}
	}
	return 0
}

// String lists the rules for the daemon's startup line, sorted.
func (w CPUWeights) String() string {
	if w.Empty() {
		return ""
	}
	var parts []string
	for _, m := range []struct {
		kind string
		m    map[string]int
	}{{RuleTrigger, w.byTrigger}, {RuleWorkflow, w.byWorkflow}} {
		for name, n := range m.m {
			parts = append(parts, fmt.Sprintf("%s:%s=%d", m.kind, name, n))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}
