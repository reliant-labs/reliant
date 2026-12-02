// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Fixtures: a root that runs one child, and the child, whose approval title
// tells versions apart.
const (
	rootYAML = "name: triage\nentry: [classify]\nnodes:\n  - {id: classify, type: workflow, ref: classify}\n"
)

func childYAML(title string) string {
	return fmt.Sprintf("name: classify\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: %q}\n", title)
}

func triageBundle(title string) Bundle {
	return Bundle{Workflows: []File{
		{Path: "triage.yaml", Content: []byte(rootYAML)},
		{Path: "classify.yaml", Content: []byte(childYAML(title))},
	}}
}

func mustPrepare(t *testing.T, name string, b Bundle) *Prepared {
	t.Helper()
	p, err := Prepare(context.Background(), name, b, DefaultLimits())
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return p
}

// refused asserts Prepare refuses b with a problem containing want.
func refused(t *testing.T, name string, b Bundle, lim Limits, want string) {
	t.Helper()
	_, err := Prepare(context.Background(), name, b, lim)
	var problems *Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Prepare = %v, want a refusal containing %q", err, want)
	}
	if !strings.Contains(problems.Error(), want) {
		t.Fatalf("Prepare refused with %q, want it to say %q", problems.Error(), want)
	}
}

func TestPrepareAcceptsARootAndItsChild(t *testing.T) {
	p := mustPrepare(t, "triage", triageBundle("v1"))
	if p.Name != "triage" || p.Root.GetName() != "triage" {
		t.Fatalf("name %q root %q, want triage", p.Name, p.Root.GetName())
	}
	if len(p.Workflows) != 2 {
		t.Fatalf("stored %d workflows, want 2", len(p.Workflows))
	}
	for _, w := range p.Workflows {
		if !strings.HasPrefix(w.RelativePath, ".reliant/workflows/") {
			t.Errorf("stored path %q is not project-relative", w.RelativePath)
		}
	}
	if len(p.MachineRequirements) != 0 {
		t.Errorf("machine requirements %v, want none", p.MachineRequirements)
	}
	// One workflow may be published with no name.
	single := mustPrepare(t, "", Bundle{Workflows: []File{{Path: "c.yaml", Content: []byte(childYAML("x"))}}})
	if single.Name != "classify" {
		t.Errorf("unnamed single-workflow bundle published as %q, want classify", single.Name)
	}
}

func TestBundleHashIgnoresFileOrderAndSeesContent(t *testing.T) {
	a := mustPrepare(t, "triage", triageBundle("v1"))
	b := triageBundle("v1")
	b.Workflows[0], b.Workflows[1] = b.Workflows[1], b.Workflows[0]
	if mustPrepare(t, "triage", b).Hash != a.Hash {
		t.Error("the same files in another order hash differently")
	}
	if mustPrepare(t, "triage", triageBundle("v2")).Hash == a.Hash {
		t.Error("different content hashes the same")
	}
}

func TestPrepareReportsMachineRequirements(t *testing.T) {
	b := Bundle{Workflows: []File{{Path: "sh.yaml", Content: []byte(
		"name: sh\nentry: [x]\nnodes:\n  - id: x\n    type: run\n    args: {command: echo hi}\n")}}}
	p := mustPrepare(t, "", b)
	if len(p.MachineRequirements) == 0 {
		t.Fatal("a shell run reports no machine requirement")
	}
}

func TestPrepareRefusals(t *testing.T) {
	lim := DefaultLimits()
	t.Run("not a workflow file", func(t *testing.T) {
		b := triageBundle("v1")
		b.Workflows = append(b.Workflows, File{Path: "triage/scenarios/happy.yaml", Content: []byte("name: happy\n")})
		refused(t, "triage", b, lim, "not a workflow definition")
	})
	t.Run("missing child", func(t *testing.T) {
		refused(t, "triage", Bundle{Workflows: []File{{Path: "triage.yaml", Content: []byte(rootYAML)}}}, lim, "classify")
	})
	t.Run("unknown key", func(t *testing.T) {
		refused(t, "", Bundle{Workflows: []File{{Path: "x.yaml", Content: []byte("name: x\nentry: [a]\nbogus: 1\nnodes:\n  - {id: a, type: approval, args: {title: t}}\n")}}}, lim, "does not parse")
	})
	t.Run("no workflow", func(t *testing.T) {
		refused(t, "", Bundle{}, lim, "holds no workflow")
	})
	t.Run("two workflows and no name", func(t *testing.T) {
		refused(t, "", triageBundle("v1"), lim, "name the one to publish")
	})
	t.Run("unknown root", func(t *testing.T) {
		refused(t, "nope", triageBundle("v1"), lim, "nope")
	})
	t.Run("escaping path", func(t *testing.T) {
		refused(t, "", Bundle{Workflows: []File{{Path: "../x.yaml", Content: []byte(childYAML("x"))}}}, lim, "relative slash-separated path")
	})
	t.Run("not yaml", func(t *testing.T) {
		refused(t, "", Bundle{Workflows: []File{{Path: "x.txt", Content: []byte(childYAML("x"))}}}, lim, ".yaml or .yml")
	})
	t.Run("file too big", func(t *testing.T) {
		small := lim
		small.MaxFileBytes = 10
		refused(t, "", Bundle{Workflows: []File{{Path: "x.yaml", Content: []byte(childYAML("x"))}}}, small, "bytes; at most 10")
	})
	t.Run("too many files", func(t *testing.T) {
		few := lim
		few.MaxWorkflowFiles = 1
		refused(t, "triage", triageBundle("v1"), few, "at most 1 may be published")
	})
	t.Run("too many nodes", func(t *testing.T) {
		few := lim
		few.MaxNodes = 0
		refused(t, "", Bundle{Workflows: []File{{Path: "x.yaml", Content: []byte(childYAML("x"))}}}, few, "nodes; a published workflow may have at most 0")
	})
	t.Run("hosted use", func(t *testing.T) {
		refused(t, "", Bundle{Workflows: []File{{Path: "x.yaml", Content: []byte(
			"name: x\nentry: [a]\nnodes:\n  - id: a\n    type: action\n    uses: http/request@1\n    hosted_use: reliant_approvals\n    with: {url: 'https://api.reliantlabs.io/x', method: POST}\n")}}}, lim, "hosted_use")
	})
	t.Run("server action", func(t *testing.T) {
		refused(t, "", Bundle{Workflows: []File{{Path: "x.yaml", Content: []byte(
			"name: x\nentry: [a]\nnodes:\n  - id: a\n    type: action\n    uses: reliant/pr.next@1\n")}}}, lim, "Reliant-internal action")
	})
	t.Run("cycle", func(t *testing.T) {
		refused(t, "a", Bundle{Workflows: []File{
			{Path: "a.yaml", Content: []byte("name: a\nentry: [b]\nnodes:\n  - {id: b, type: workflow, ref: b}\n")},
			{Path: "b.yaml", Content: []byte("name: b\nentry: [a]\nnodes:\n  - {id: a, type: workflow, ref: a}\n")},
		}}, lim, "cycle")
	})
	t.Run("too deep", func(t *testing.T) {
		shallow := lim
		shallow.MaxDepth = 1
		refused(t, "triage", triageBundle("v1"), shallow, "at most 1 deep")
	})
	t.Run("preset does not parse", func(t *testing.T) {
		b := triageBundle("v1")
		b.Presets = []File{{Path: "p.yaml", Content: []byte("params: [unclosed")}}
		refused(t, "triage", b, lim, "preset")
	})
}
