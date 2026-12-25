// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"

	// Registers the activity schemas the validator checks nodes against.
	_ "github.com/reliant-labs/reliant/internal/workflow/runtime/activities"
)

// memoryLine is a phrase of the memory line in every drafting prompt.
const memoryLine = "If you remember a learning, it is only a proposal a person approves"

// draftingAgents are the agent nodes that write or edit text a person reads,
// by seed: each prompt carries the memory line. No other agent's does (the
// research steps never see the brief, the save steps copy what they are
// given).
var draftingAgents = map[string][]string{
	"deck-writer":        {"draft", "critique", "edit", "redraft"},
	"drafter":            {"draft", "critique", "edit", "redraft"},
	"event-follow-up":    {"draft", "critique", "edit", "redraft"},
	"follow-up-sender":   {"agent"},
	"founder-reminders":  {"digest"},
	"fundraising-review": {"review"},
	"growth-review":      {"review"},
	"investor-update":    {"draft", "critique", "edit", "redraft"},
	"rebuild-outreach":   {"draft", "critique", "edit", "redraft"},
	"teardown-outreach":  {"draft", "critique", "edit", "redraft"},
	"video-shotlist":     {"agent"},
}

// agentNodes is every node that runs a model (a call_llm, or a workflow or
// loop whose ref is a builtin agent), inline bodies included, by id.
func agentNodes(nodes []*reliantv1.Node, out map[string]*reliantv1.Node) map[string]*reliantv1.Node {
	for _, n := range nodes {
		ref := ""
		var inline *reliantv1.Workflow
		if w := n.GetWorkflow(); w != nil {
			ref, inline = model.CelStringRaw(w.GetRef()), w.GetInline()
		} else if l := n.GetLoop(); l != nil {
			ref, inline = model.CelStringRaw(l.GetRef()), l.GetInline()
		}
		if n.GetType() == model.NodeTypeCallLLM || (strings.HasPrefix(ref, "builtin://") && strings.HasSuffix(ref, "agent")) {
			out[n.GetId()] = n
		}
		if inline != nil {
			agentNodes(inline.GetNodes(), out)
		}
	}
	return out
}

// Every seed that runs an agent declares the gtm memory namespace (it reads
// gtm, then general, and files what it learns under gtm), and the validator
// accepts it; a seed with no agent declares none. Each drafting agent's
// prompt says what memory holds and what never goes there.
func TestDefaultWorkflowTemplatesMemory(t *testing.T) {
	withAgent := 0
	for _, d := range gtm.DefaultWorkflowTemplates() {
		t.Run(d.Key, func(t *testing.T) {
			wf, err := wfyaml.ParseWorkflow([]byte(d.Definition))
			require.NoError(t, err)
			result, err := v2.ValidateYAMLResult([]byte(d.Definition), nil)
			require.NoError(t, err)
			for _, e := range result.Errors() {
				t.Errorf("%v: %s", e.Path, e.Message)
			}

			agents := agentNodes(wf.GetNodes(), map[string]*reliantv1.Node{})
			if len(agents) == 0 {
				assert.Nil(t, wf.GetMemory(), "a seed with no agent declares no memory")
				assert.NotContains(t, d.Definition, memoryLine)
				return
			}
			withAgent++
			m := wf.GetMemory()
			require.NotNil(t, m, "a seed that runs an agent declares memory:")
			assert.Equal(t, "gtm", m.GetNamespace())
			assert.Equal(t, []string{"gtm", "general"}, m.GetRead())
			assert.Equal(t, "gtm", m.GetWrite())

			drafting := draftingAgents[d.Key]
			for id, n := range agents {
				prompt := model.CelStringRaw(model.NodeThreadConfig(n).GetInject().GetContent())
				if slices.Contains(drafting, id) {
					assert.Contains(t, prompt, memoryLine, "drafting agent %s", id)
				} else {
					assert.NotContains(t, prompt, memoryLine, "agent %s drafts nothing", id)
				}
			}
			for _, id := range drafting {
				assert.Contains(t, agents, id, "drafting agent %s", id)
			}
		})
	}
	assert.Positive(t, withAgent)
}
