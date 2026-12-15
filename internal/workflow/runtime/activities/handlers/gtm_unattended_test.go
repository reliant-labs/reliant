// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// An unattended run whose step does not name send_gtm_email is refused at
// execution, before the tool (and so any auto-send rule) is reached, however
// the call arrived; a step that names it gets past this gate, and the tool's
// own checks decide. The set crosses the wire as it does in production.
func TestCapabilityRefusal_UnattendedGtmSendNeedsTheToolNamed(t *testing.T) {
	call := message.ToolCall{ID: "call-send", Name: tools.ToolSendGtmEmail, Input: `{"item_id":"item-1","expected_revision":3}`}
	resolve := func(preloaded, loadable []string, unattended bool) *tools.Capabilities {
		caps := tools.ResolveCapabilities(tools.CapabilityInputs{
			Access:           tools.ResolveToolAccess(preloaded, loadable, nil),
			Permission:       tools.PermissionMutating,
			Unattended:       unattended,
			EntitledFeatures: map[string]bool{string(featuregate.GTM): true},
		})
		return tools.CapabilitiesFromProto(caps.Proto())
	}

	for _, decl := range [][2][]string{
		{{"tag:gtm"}, nil},
		{{"*"}, nil},
		{{tools.ToolView}, {tools.LoadableWildcard}},
	} {
		refusal := capabilityRefusal(resolve(decl[0], decl[1], true), call)
		assert.Contains(t, refusal, "unattended runs can't send GTM emails", "%v", decl)
	}
	// A person's turn: offered when swept in, loadable when "*" is.
	assert.Empty(t, capabilityRefusal(resolve([]string{"tag:gtm"}, nil, false), call))
	assert.Contains(t, capabilityRefusal(resolve([]string{tools.ToolView}, []string{tools.LoadableWildcard}, false), call), "Load it first")
	assert.Empty(t, capabilityRefusal(resolve([]string{tools.ToolView, tools.ToolSendGtmEmail}, nil, true), call), "named by the step")
}
