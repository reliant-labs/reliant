// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const gatedCardOrg = "55949942-3ee9-4cfc-bb7c-817bdba75186"

// gatedCardSummary is the approval card of a workflow whose agent declares
// tools, with gate deciding entitlement in the one org gatedCardOrg.
func gatedCardSummary(t *testing.T, gate featuregate.Gate, toolsConfig string) string {
	t.Helper()
	snap := gatedCardSnapshot(t, gate, toolsConfig, []string{gatedCardOrg}, nil)
	return strings.Join(snap.Summary, "\n")
}

// gatedCardSnapshot is gatedCardSummary's snapshot for an activation whose
// org set (activationOrgs) resolves to orgs, or fails with orgsErr.
func gatedCardSnapshot(t *testing.T, gate featuregate.Gate, toolsConfig string, orgs []string, orgsErr error) *activationSnapshot {
	t.Helper()
	return gatedCardSnapshotWith(t, gate, toolsConfig, func() ([]string, error) { return orgs, orgsErr })
}

// gatedCardSnapshotWith is gatedCardSnapshot with the org set resolved by
// orgsOf.
func gatedCardSnapshotWith(t *testing.T, gate featuregate.Gate, toolsConfig string, orgsOf func() ([]string, error)) *activationSnapshot {
	t.Helper()
	repo := &MockRepository{}
	repo.ListSettingsByKeyFunc = func(context.Context, string, string) ([]*db.Setting, error) { return nil, nil }
	root, err := wfyaml.ParseWorkflow([]byte(`name: gated-card
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [fast]}
      tools_config:
` + toolsConfig))
	require.NoError(t, err)
	svc := NewTestTrigger(t, WithTriggerDeps(Deps{DefaultDecisions: &StubDefaultDecisions{},
		Logger:         testkit.Logger(t),
		Config:         &config.Config{},
		Repo:           repo,
		Chats:          &MockChats{},
		Owners:         &MockOwners{},
		Firings:        &MockFirings{},
		WebhookSecrets: &MockWebhookSecrets{},
		Triggers:       &MockTriggers{},
		FiringReads:    &MockFiringReads{},
		Registrations:  &MockRegistrationReads{},
		TriggerWrites:  &MockTriggerWrites{},
		Projects:       projectaccesstest.For(repo),
		Pools:          &MockPools{},
		OrgMoves:       &MockOrgMoveResumer{},
		Gate:           gate,
	}))
	snap, err := svc.activationSnapshot(context.Background(), "owner", &pb.TriggerDefinition{Workflow: "project://gated-card"}, root, orgsOf)
	require.NoError(t, err)
	return snap
}

// The approval card names a feature-gated tool only to an owner entitled to
// its feature in the activation's org; to anyone else a tag or "*" does not
// expand to it, exactly as if it did not exist. No real tool is gated yet, so
// websearch is gated for the test (tools.GateToolForTest: not parallel).
func TestActivationCardNamesGatedToolsOnlyToEntitledOwners(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	const byTag = "        preloaded_tools: [tag:web]\n        loadable_tools: [view]\n"

	entitled := &featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, user, org string) (bool, error) {
		return f == featuregate.GTM && user == "owner" && org == gatedCardOrg, nil
	}}
	assert.Contains(t, gatedCardSummary(t, entitled, byTag), tools.ToolWebSearch)
	assert.Equal(t, 1, entitled.CallCount("Allowed"), "asked once per feature")

	for name, gate := range map[string]featuregate.Gate{
		"not entitled": &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return false, nil }},
		"no gate":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			summary := gatedCardSummary(t, gate, byTag)
			assert.NotContains(t, summary, tools.ToolWebSearch)
			assert.Contains(t, summary, tools.ToolFetch, "the rest of the tag is still listed")
			assert.Equal(t, strings.ReplaceAll(summary, tools.ToolWebSearch, ""), summary)
		})
	}

	t.Run("a declaration that reaches no gated tool never asks", func(t *testing.T) {
		gate := &featuregate.MockGate{}
		gatedCardSummary(t, gate, "        preloaded_tools: [fetch]\n        loadable_tools: [view]\n")
		assert.Zero(t, gate.CallCount("Allowed"))
	})

	t.Run("a tool bound by name reads as an unknown one", func(t *testing.T) {
		const bound = "        preloaded_tools: [fetch]\n        loadable_tools: []\n        tools:\n          websearch: {query: x}\n"
		assert.NotContains(t, gatedCardSummary(t, nil, bound), "Fixed tool binding: "+tools.ToolWebSearch)
		entitled := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return true, nil }}
		assert.Contains(t, gatedCardSummary(t, entitled, bound), "Fixed tool binding: "+tools.ToolWebSearch)
	})
}

// No invoke_tool node can run a gated tool (none is node-exposed), so the
// card discloses one as it discloses any unknown tool.
func TestNodeDisclosureTreatsGatedToolsAsUnknown(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	node := func(tool string) *pb.Node {
		return &pb.Node{Id: "n", Type: "invoke_tool", Args: &pb.Node_InvokeTool{InvokeTool: &pb.InvokeToolArgs{Tool: &pb.CelString{Value: &pb.CelString_Literal{Literal: tool}}}}}
	}
	gated := strings.Join(nodePrivilegeDisclosure(node(tools.ToolWebSearch), nil, "", nil), "\n")
	unknown := strings.Join(nodePrivilegeDisclosure(node("zz_no_such_tool"), nil, "", nil), "\n")
	assert.Equal(t, unknown, gated)
}

const gatedCardOtherOrg = "org-the-trigger-moves-from"

// An activation that belongs to two orgs (the row's and the existing
// trigger's) names a gated tool only to an owner entitled in both. Any
// refusal, gate error or unresolved org set hides it.
func TestActivationCardNamesGatedToolsOnlyWhenEntitledInEveryOrg(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	const byTag = "        preloaded_tools: [tag:web]\n        loadable_tools: [view]\n"
	both := []string{gatedCardOrg, gatedCardOtherOrg}
	gateFor := func(answer func(org string) (bool, error)) *featuregate.MockGate {
		return &featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, user, org string) (bool, error) {
			assert.Equal(t, featuregate.GTM, f)
			assert.Equal(t, "owner", user)
			return answer(org)
		}}
	}
	shown := func(snap *activationSnapshot) bool {
		return strings.Contains(strings.Join(snap.Summary, "\n"), tools.ToolWebSearch)
	}

	t.Run("entitled in both: shown", func(t *testing.T) {
		gate := gateFor(func(string) (bool, error) { return true, nil })
		assert.True(t, shown(gatedCardSnapshot(t, gate, byTag, both, nil)))
		assert.Equal(t, 2, gate.CallCount("Allowed"), "asked once per org")
	})
	for name, answer := range map[string]func(org string) (bool, error){
		"entitled in the row's org only":      func(org string) (bool, error) { return org == gatedCardOrg, nil },
		"entitled in the other org only":      func(org string) (bool, error) { return org == gatedCardOtherOrg, nil },
		"a gate error for the row's org":      func(org string) (bool, error) { return org != gatedCardOrg, errIf(org == gatedCardOrg) },
		"a gate error for the other org":      func(org string) (bool, error) { return org != gatedCardOtherOrg, errIf(org == gatedCardOtherOrg) },
		"a gate error that still answers yes": func(string) (bool, error) { return true, errors.New("membership outage") },
	} {
		t.Run(name+": hidden", func(t *testing.T) {
			assert.False(t, shown(gatedCardSnapshot(t, gateFor(answer), byTag, both, nil)))
		})
	}
	t.Run("no orgs: hidden, the gate never asked", func(t *testing.T) {
		gate := gateFor(func(string) (bool, error) { return true, nil })
		assert.False(t, shown(gatedCardSnapshot(t, gate, byTag, nil, nil)))
		assert.Zero(t, gate.CallCount("Allowed"))
	})
	t.Run("the org set cannot be resolved: hidden", func(t *testing.T) {
		gate := gateFor(func(string) (bool, error) { return true, nil })
		snap := gatedCardSnapshot(t, gate, byTag, both, errors.New("default org unavailable"))
		assert.False(t, shown(snap))
		assert.Empty(t, snap.EntitlementOrgs)
	})
	t.Run("no gate: hidden", func(t *testing.T) {
		assert.False(t, shown(gatedCardSnapshot(t, nil, byTag, both, nil)))
	})
}

func errIf(fail bool) error {
	if fail {
		return errors.New("membership outage")
	}
	return nil
}

// When the closure reaches a gated tool, the org set is in the snapshot,
// sorted, and so in the approval hash: an approval given under one org set
// does not match a card for another, while the order activationOrgs lists
// them in does not matter.
func TestActivationApprovalHashBindsTheOrgSet(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	const reachesGated = "        preloaded_tools: [tag:web]\n        loadable_tools: [view]\n"
	hash := func(orgs []string) string {
		t.Helper()
		snap := gatedCardSnapshot(t, nil, reachesGated, orgs, nil)
		raw, err := activationApprovalRaw("definition", "previous", snap)
		require.NoError(t, err)
		return activationApprovalHash(raw, "title")
	}
	one := hash([]string{gatedCardOrg})
	pair := hash([]string{gatedCardOrg, gatedCardOtherOrg})
	assert.NotEqual(t, one, pair, "adding an org changes the hash")
	assert.NotEqual(t, one, hash([]string{gatedCardOtherOrg}), "another org changes the hash")
	assert.NotEqual(t, one, hash(nil), "losing the org changes the hash")
	assert.Equal(t, pair, hash([]string{gatedCardOtherOrg, gatedCardOrg, gatedCardOrg, ""}), "sorted, deduplicated, blanks dropped")
	assert.Equal(t, []string{gatedCardOrg, gatedCardOtherOrg}, gatedCardSnapshot(t, nil, reachesGated, []string{gatedCardOtherOrg, gatedCardOrg}, nil).EntitlementOrgs, "recorded sorted")
}

// mainActivationSnapshot is activationSnapshot as main has it, before
// feature gating: the struct whose JSON every approval hash on main is
// built from.
type mainActivationSnapshot struct {
	Workflows       map[string]string
	Presets         map[string]*preset.Preset
	EffectiveInputs map[string]any
	ToolBindings    any
	Connection      any
	Summary         []string
	Capabilities    automationpolicy.Capabilities
}

// A closure that reaches no gated tool records no org set, asks for none,
// and hashes byte for byte as main's code does, so deploying gating
// re-asks no pending approval for a card without a gated tool.
func TestActivationApprovalHashUnchangedWithoutAGatedTool(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	asked := false
	gate := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return true, nil }}
	snap := gatedCardSnapshotWith(t, gate, "        preloaded_tools: [fetch]\n        loadable_tools: [view]\n", func() ([]string, error) {
		asked = true
		return []string{gatedCardOrg, gatedCardOtherOrg}, nil
	})
	assert.False(t, asked, "the org set is never resolved")
	assert.Zero(t, gate.CallCount("Allowed"), "the gate is never asked")
	assert.Nil(t, snap.EntitlementOrgs)

	raw, err := activationApprovalRaw("definition", "previous", snap)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "EntitlementOrgs")

	onMain, err := json.Marshal(struct {
		Definition string
		Previous   string
		Closure    *mainActivationSnapshot
	}{"definition", "previous", &mainActivationSnapshot{
		Workflows: snap.Workflows, Presets: snap.Presets, EffectiveInputs: snap.EffectiveInputs,
		ToolBindings: snap.ToolBindings, Connection: snap.Connection, Summary: snap.Summary, Capabilities: snap.Capabilities,
	}})
	require.NoError(t, err)
	assert.Equal(t, string(onMain), string(raw), "the raw form main hashes")
	golden := sha256.Sum256(append(onMain, []byte("title")...))
	assert.Equal(t, fmt.Sprintf("%x", golden), activationApprovalHash(raw, "title"), "the hash main computes")
}

// The card only discloses; it is not the gate. Whatever it showed, a run's
// tools come from the turn's own entitlement (call_llm's entitledFeatures,
// as the run's owner in the run's org) and execution refuses anything else
// as an unknown tool. So a tool the card hid stays refused, and a tool the
// card showed is still refused on a turn that is not entitled: the card can
// under-show, never grant.
func TestActivationCardNeverGrantsAGatedTool(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)
	const byTag = "        preloaded_tools: [tag:web]\n        loadable_tools: [view]\n"
	const unknown = "zz_no_such_tool"
	asUnknown := func(text string) string { return strings.ReplaceAll(text, unknown, tools.ToolWebSearch) }
	// A turn of the run: its capability set as call_llm resolves it, with the
	// turn's entitlement, then as execute_tools receives it on the wire.
	turn := func(entitled map[string]bool) *tools.Capabilities {
		caps := tools.ResolveCapabilities(tools.CapabilityInputs{
			Access:           tools.ResolveToolAccess([]string{"tag:web"}, []string{tools.ToolView}, nil),
			Permission:       tools.PermissionMutating,
			EntitledFeatures: entitled,
		})
		return tools.CapabilitiesFromProto(caps.Proto())
	}
	refusedAsUnknown := func(t *testing.T, caps *tools.Capabilities) {
		t.Helper()
		assert.False(t, caps.Offers(tools.ToolWebSearch))
		assert.False(t, caps.CanLoad(tools.ToolWebSearch))
		assert.Equal(t, asUnknown(caps.Explain(unknown)), caps.Explain(tools.ToolWebSearch), "execute_tools refuses it as an unknown tool")
		executor := toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{}))
		ctx := tools.WithCapabilities(context.Background(), caps)
		got := executor.ExecuteTool(ctx, tools.ToolWebSearch, `{}`, "call-1", 0, map[string]interface{}{"chat_id": "chat-1", "thread": "thread-1"})
		want := executor.ExecuteTool(ctx, unknown, `{}`, "call-1", 0, map[string]interface{}{"chat_id": "chat-1", "thread": "thread-1"})
		assert.Equal(t, "TOOL_NOT_FOUND", got.ErrorCode, "the executor does not find it either")
		assert.Equal(t, asUnknown(want.Content), got.Content)
	}

	t.Run("hidden on the card, refused at execution", func(t *testing.T) {
		notEntitled := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return false, nil }}
		require.NotContains(t, strings.Join(gatedCardSnapshot(t, notEntitled, byTag, []string{gatedCardOrg}, nil).Summary, "\n"), tools.ToolWebSearch)
		refusedAsUnknown(t, turn(nil))
	})
	t.Run("shown on the card, still refused on a turn that is not entitled", func(t *testing.T) {
		entitled := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return true, nil }}
		require.Contains(t, strings.Join(gatedCardSnapshot(t, entitled, byTag, []string{gatedCardOrg, gatedCardOtherOrg}, nil).Summary, "\n"), tools.ToolWebSearch)
		// The entitlement was revoked (or the run is in another org) by the
		// time the run's turn asks: the turn is not entitled.
		refusedAsUnknown(t, turn(nil))
		refusedAsUnknown(t, turn(map[string]bool{"other": true}))
	})
	t.Run("only the turn's own entitlement offers it", func(t *testing.T) {
		assert.True(t, turn(map[string]bool{string(featuregate.GTM): true}).Offers(tools.ToolWebSearch))
	})
}
