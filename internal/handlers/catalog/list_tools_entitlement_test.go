package catalog_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	catalog "github.com/reliant-labs/reliant/internal/handlers/catalog"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
)

type catalogMembership struct{}

func (*catalogMembership) DefaultOrg(context.Context, string) (string, error) {
	return "default-off", nil
}

func (*catalogMembership) IsMember(_ context.Context, _, orgID string) (bool, bool, error) {
	return orgID == "default-off" || orgID == "second", true, nil
}

// A feature-gated tool is listed only to a member of some org entitled to its
// feature: the shipped gated tools (GTM's, the waits' and work's), and websearch, gated
// for the test (tools.GateToolForTest swaps process-wide state: not parallel).
func TestListTools_FeatureGatedToolsAreListedOnlyToEntitledCallers(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)

	listed := func(t *testing.T, gate featuregate.Gate) map[string]bool {
		t.Helper()
		svc := catalog.NewTestCatalog(t, catalog.WithCatalogDeps(catalog.Deps{
			Logger: testkit.Logger(t),
			Config: &config.Config{},
			Gate:   gate,
		}))
		resp, err := svc.ListTools(catalog.AuthedContext(t), connect.NewRequest(&pb.ListToolsRequest{}))
		require.NoError(t, err)
		names := map[string]bool{}
		for _, tool := range resp.Msg.GetTools() {
			names[tool.GetName()] = true
		}
		assert.Equal(t, len(names), int(resp.Msg.GetTotal()))
		return names
	}
	gatedFeatures := map[featuregate.Feature]bool{}
	for _, f := range tools.FeatureGatedTools() {
		gatedFeatures[f] = true
	}
	allowFor := func(answer bool, err error) *featuregate.MockGate {
		return &featuregate.MockGate{AllowedForUserFunc: func(_ context.Context, f featuregate.Feature, userID string) (bool, error) {
			assert.True(t, gatedFeatures[f], "asked about %q, which gates no tool", f)
			assert.NotEmpty(t, userID)
			return answer, err
		}}
	}

	t.Run("non-default opted-in org", func(t *testing.T) {
		switches, err := orgfeatures.New(orgfeatures.Deps{Writes: &orgfeatures.MockWrites{
			ListOptedInOrgsFunc: func(context.Context, string) ([]string, error) { return []string{"second"}, nil },
		}})
		require.NoError(t, err)
		members := &catalogMembership{}
		names := listed(t, featuregate.NewOptIn(switches, members))
		for name, f := range tools.FeatureGatedTools() {
			// The org switch turns on self-serve features (GTM) only.
			assert.Equal(t, f == featuregate.GTM, names[name], "gated tool %q", name)
		}
	})

	t.Run("entitled caller", func(t *testing.T) {
		gate := allowFor(true, nil)
		names := listed(t, gate)
		assert.True(t, names[tools.ToolWebSearch])
		assert.Len(t, names, len(tools.GetToolRegistry()))
		assert.Equal(t, len(gatedFeatures), gate.CallCount("AllowedForUser"), "asked once per feature")
	})
	for name, gate := range map[string]featuregate.Gate{
		"not entitled": allowFor(false, nil),
		"gate outage":  allowFor(false, errors.New("membership outage")),
		"no gate":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			names := listed(t, gate)
			assert.False(t, names[tools.ToolWebSearch])
			assert.True(t, names[tools.ToolFetch])
			for name := range tools.FeatureGatedTools() {
				assert.False(t, names[name], "gated tool %q is listed", name)
			}
			assert.Len(t, names, len(tools.GetToolRegistry())-len(tools.FeatureGatedTools()))
		})
	}
}

// A deprecated tool is still listed — a workflow that names it keeps it — but
// in its own category, its description leading with what replaces it
// (tools.DeprecateToolForTest swaps process-wide state: not parallel).
func TestListTools_DeprecatedToolsAreListedApart(t *testing.T) {
	tools.DeprecateToolForTest(t, "gmail__message_send", "Use gmail__send_message.")

	svc := catalog.NewTestCatalog(t, catalog.WithCatalogDeps(catalog.Deps{
		Logger: testkit.Logger(t),
		Config: &config.Config{},
	}))
	resp, err := svc.ListTools(catalog.AuthedContext(t), connect.NewRequest(&pb.ListToolsRequest{}))
	require.NoError(t, err)
	byName := map[string]*pb.ToolInfo{}
	for _, tool := range resp.Msg.GetTools() {
		byName[tool.GetName()] = tool
	}
	require.Contains(t, byName, "gmail__message_send")
	assert.Equal(t, "Deprecated", byName["gmail__message_send"].GetCategory())
	assert.Regexp(t, `^Deprecated: Use gmail__send_message\. \S`, byName["gmail__message_send"].GetDescription())
	assert.NotEqual(t, "Deprecated", byName["gmail__attachment_get"].GetCategory())
}
