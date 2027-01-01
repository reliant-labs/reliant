package catalog

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	_ "github.com/reliant-labs/reliant/internal/workflow/runtime/activities"
)

// invokeToolPicker is the options ListNodes gives invoke_tool's Tool field,
// asked as a signed-in caller or as nobody.
func invokeToolPicker(t *testing.T, svc *Service, signedIn bool) []*reliantv1.NodeFieldOption {
	t.Helper()
	ctx := context.Background()
	if signedIn {
		ctx = AuthedContext(t)
	}
	resp, err := svc.ListNodes(ctx, connect.NewRequest(&reliantv1.ListNodesRequest{}))
	require.NoError(t, err)
	var tool *reliantv1.NodeInputField
	for _, node := range resp.Msg.GetNodes() {
		if node.GetId() != "invoke_tool" {
			continue
		}
		for _, f := range node.GetInputFields() {
			if f.GetName() == "tool" {
				tool = f
			}
		}
	}
	require.NotNil(t, tool, "invoke_tool.tool is a builder field")
	assert.Equal(t, "node_tool", tool.GetUiHint())
	return tool.GetOptions()
}

// The editor's Tool field on Run Tool (invoke_tool) is a picker, and what it
// offers is exactly the set validation accepts: the tools that opted in to
// node exposure. Naming any other tool is an error, so offering the whole
// registry would offer mostly wrong answers. A feature-gated one
// (record_gtm_reply) is offered only to a caller entitled to its feature, as
// ListTools lists it: to anyone else it does not exist.
func TestListNodes_InvokeToolOffersTheNodeExposedTools(t *testing.T) {
	gated := tools.ToolRecordGtmReply
	_, isGated := tools.FeatureGate(gated)
	require.True(t, isGated)
	require.True(t, tools.IsNodeExposedTool(gated))

	var all, ungated []string
	gatedFeatures := map[featuregate.Feature]bool{}
	for _, exposure := range tools.NodeExposedTools() {
		all = append(all, exposure.Tool)
		if f, g := tools.FeatureGate(exposure.Tool); g {
			gatedFeatures[f] = true
		} else {
			ungated = append(ungated, exposure.Tool)
		}
	}
	values := func(options []*reliantv1.NodeFieldOption) []string {
		var got []string
		for _, option := range options {
			got = append(got, option.GetValue())
			assert.NotEmpty(t, option.GetDescription(), "%s needs a one-line description for the picker", option.GetValue())
			assert.NotContains(t, option.GetDescription(), "\n")
		}
		return got
	}
	withGate := func(gate featuregate.Gate) *Service {
		return NewTestCatalog(t, WithCatalogDeps(Deps{Logger: testkit.Logger(t), Config: &config.Config{}, Gate: gate}))
	}
	allowFor := func(answer bool, err error) *featuregate.MockGate {
		return &featuregate.MockGate{AllowedForUserFunc: func(_ context.Context, f featuregate.Feature, userID string) (bool, error) {
			assert.True(t, gatedFeatures[f], "asked about %q, which gates no node-exposed tool", f)
			assert.NotEmpty(t, userID)
			return answer, err
		}}
	}

	t.Run("entitled caller: every node-exposed tool", func(t *testing.T) {
		gate := allowFor(true, nil)
		assert.Equal(t, all, values(invokeToolPicker(t, withGate(gate), true)))
		assert.Equal(t, len(gatedFeatures), gate.CallCount("AllowedForUser"), "asked once per feature")
	})
	for name, c := range map[string]struct {
		gate     featuregate.Gate
		signedIn bool
	}{
		"not entitled": {allowFor(false, nil), true},
		"gate outage":  {allowFor(false, errors.New("membership outage")), true},
		"no gate":      {nil, true},
		"no caller":    {allowFor(true, nil), false},
	} {
		t.Run("not entitled, the gated tool is not offered: "+name, func(t *testing.T) {
			got := values(invokeToolPicker(t, withGate(c.gate), c.signedIn))
			assert.Equal(t, ungated, got)
			assert.NotContains(t, got, gated)
		})
	}
}

func TestFirstSentence(t *testing.T) {
	assert.Equal(t, "Generate an image.", firstSentence("Generate an image. It costs money."))
	assert.Equal(t, "One line", firstSentence("One line\nSecond line. More."))
	assert.Equal(t, "No end", firstSentence("  No end  "))
}
