// Copyright (c) 2026 Reliant Labs
package tools

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
)

// These gate websearch for the length of each test (GateToolForTest), so the
// machinery is tested on a tool whose tags and placement they pick; the
// shipped GTM tools are covered in gtm_tools_test.go. That swaps process-wide
// state, so none of them runs in parallel; Go runs every parallel test after
// them.

// gatedTool is the registry tool the tests gate. It carries the web tag,
// which fetch also carries, so a tag load shows one tool hidden and one not.
const gatedTool = ToolWebSearch

// unknownTool is a name no registry or MCP tool has.
const unknownTool = "zz_no_such_tool"

// asUnknown is what a refusal of unknownTool says, spoken about name.
func asUnknown(refusal, name string) string {
	return strings.ReplaceAll(refusal, unknownTool, name)
}

func gateForTest(t *testing.T) {
	t.Helper()
	GateToolForTest(t, gatedTool, featuregate.GTM)
}

// entitledCaps resolves a "*"-loadable node that preloads view and grants,
// with entitled as the owner's entitlements.
func entitledCaps(entitled map[string]bool, preloaded []string, grants ...string) *Capabilities {
	return ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess(preloaded, []string{LoadableWildcard}, nil),
		Permission:       PermissionMutating,
		Grants:           grants,
		EntitledFeatures: entitled,
	})
}

func TestFeatureGated_NotEntitledToolDoesNotExist(t *testing.T) {
	gateForTest(t)

	for name, entitled := range map[string]map[string]bool{
		"no entitlements":          nil,
		"another feature":          {"other": true},
		"the feature, named false": {string(featuregate.GTM): false},
	} {
		t.Run(name, func(t *testing.T) {
			caps := entitledCaps(entitled, []string{ToolView, gatedTool, ToolFetch})

			assert.False(t, caps.Offers(gatedTool), "a preloaded gated tool is not offered")
			assert.True(t, caps.Offers(ToolFetch))
			assert.False(t, caps.CanLoad(gatedTool))
			assert.False(t, caps.Searchable(gatedTool))
			assert.NotContains(t, caps.Deferred(), gatedTool, "load_tool's advertised list never names it")
			assert.NotContains(t, caps.EntitledFeatures, string(featuregate.GTM))

			// Every refusal is byte-for-byte the unknown tool's.
			assert.Equal(t, asUnknown(caps.LoadRefusal(unknownTool), gatedTool), caps.LoadRefusal(gatedTool))
			assert.Equal(t, asUnknown(caps.Explain(unknownTool), gatedTool), caps.Explain(gatedTool))

			for _, query := range []string{gatedTool, "web", "search"} {
				for _, r := range SearchTools(query, caps) {
					assert.NotEqual(t, gatedTool, r.Name, "search %q listed the gated tool", query)
				}
			}

			ctx := toolCtxWithCaps(t, caps)
			tool := &loadToolTool{}

			byName, err := tool.Execute(ctx, LoadToolParams{Name: gatedTool})
			require.NoError(t, err)
			unknown, err := tool.Execute(ctx, LoadToolParams{Name: unknownTool})
			require.NoError(t, err)
			assert.True(t, byName.IsError)
			assert.Equal(t, asUnknown(unknown.Content, gatedTool), byName.Content)
			assert.Empty(t, grantsOf(t, byName))

			byTag, err := tool.Execute(ctx, LoadToolParams{Name: "tag:" + string(TagWeb)})
			require.NoError(t, err)
			assert.NotContains(t, byTag.Content, gatedTool, "a tag load neither loads nor refuses it by name")
			assert.NotContains(t, grantsOf(t, byTag), gatedTool)

			search, err := tool.Execute(ctx, LoadToolParams{Query: "web"})
			require.NoError(t, err)
			assert.NotContains(t, search.Content, gatedTool)
		})
	}
}

// A tag every one of whose tools is hidden reads as a tag no tool carries.
func TestFeatureGated_TagOfOnlyHiddenTools(t *testing.T) {
	gateForTest(t)
	GateToolForTest(t, ToolFetch, featuregate.GTM)

	caps := entitledCaps(nil, []string{ToolView})
	ctx := toolCtxWithCaps(t, caps)
	resp, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: "tag:" + string(TagWeb)})
	require.NoError(t, err)
	unknown, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: "tag:zz_no_such_tag"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Equal(t, strings.ReplaceAll(unknown.Content, "zz_no_such_tag", string(TagWeb)), resp.Content, "a tag of only hidden tools is an unknown tag")
	assert.NotContains(t, caps.KnownTags(), string(TagWeb))
}

func TestFeatureGated_EntitledToolLoadsSearchesAndIsOffered(t *testing.T) {
	gateForTest(t)
	entitled := map[string]bool{string(featuregate.GTM): true}

	preloaded := entitledCaps(entitled, []string{ToolView, gatedTool})
	assert.True(t, preloaded.Offers(gatedTool))
	assert.Equal(t, []string{string(featuregate.GTM)}, preloaded.EntitledFeatures)

	caps := entitledCaps(entitled, []string{ToolView})
	assert.False(t, caps.Offers(gatedTool))
	assert.True(t, caps.CanLoad(gatedTool))
	assert.True(t, caps.Searchable(gatedTool))
	assert.Contains(t, caps.Deferred(), gatedTool)

	found := false
	for _, r := range SearchTools(gatedTool, caps) {
		found = found || r.Name == gatedTool
	}
	assert.True(t, found, "search lists the entitled tool")

	ctx := toolCtxWithCaps(t, caps)
	resp, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: gatedTool})
	require.NoError(t, err)
	assert.False(t, resp.IsError, resp.Content)
	assert.Equal(t, []string{gatedTool}, grantsOf(t, resp))

	byTag, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: "tag:" + string(TagWeb)})
	require.NoError(t, err)
	assert.Contains(t, grantsOf(t, byTag), gatedTool)
}

// A grant made while entitled does not outlive a revocation: the next turn's
// set, resolved without the entitlement, offers nothing it granted.
func TestFeatureGated_GrantDroppedAfterRevocation(t *testing.T) {
	gateForTest(t)

	granted := entitledCaps(map[string]bool{string(featuregate.GTM): true}, []string{ToolView}, gatedTool)
	require.True(t, granted.Offers(gatedTool))

	revoked := entitledCaps(nil, []string{ToolView}, gatedTool)
	assert.False(t, revoked.Offers(gatedTool))
	assert.Equal(t, asUnknown(revoked.Explain(unknownTool), gatedTool), revoked.Explain(gatedTool))
}

// execute_tools on any worker decides from the set on the wire, so the
// entitlement must survive the round trip — and a set that predates the field
// entitles nothing.
func TestFeatureGated_EntitlementsRoundTripTheWire(t *testing.T) {
	gateForTest(t)

	caps := entitledCaps(map[string]bool{string(featuregate.GTM): true, "beta": true, "off": false}, []string{ToolView, gatedTool})
	wire := caps.Proto()
	assert.Equal(t, []string{"beta", string(featuregate.GTM)}, wire.GetEntitledFeatures())

	back := CapabilitiesFromProto(wire)
	require.NotNil(t, back)
	assert.Equal(t, caps, back)
	assert.True(t, back.Offers(gatedTool))
	assert.True(t, back.CanLoad(gatedTool))

	old := CapabilitiesFromProto(&reliantv1.ToolCapabilities{Permission: PermissionMutating, LoadableAll: true})
	require.NotNil(t, old)
	assert.False(t, old.CanLoad(gatedTool), "a set with no entitled_features reaches no gated tool")

	legacy := LegacyCapabilities(false)
	assert.False(t, legacy.CanLoad(gatedTool), "the legacy policy entitles nothing")
	assert.Equal(t, asUnknown(legacy.Explain(unknownTool), gatedTool), legacy.Explain(gatedTool))
}

func TestReachedGatedFeatures(t *testing.T) {
	gateForTest(t)

	assert.Equal(t, []featuregate.Feature{featuregate.GTM, featuregate.Wait, featuregate.Work}, ReachedGatedFeatures(ResolveToolAccess(nil, []string{LoadableWildcard}, nil)))
	assert.Equal(t, []featuregate.Feature{featuregate.GTM}, ReachedGatedFeatures(ResolveToolAccess([]string{gatedTool}, []string{ToolView}, nil)))
	assert.Equal(t, []featuregate.Feature{featuregate.GTM}, ReachedGatedFeatures(ResolveToolAccess(nil, []string{"tag:web"}, nil)))
	assert.Empty(t, ReachedGatedFeatures(ResolveToolAccess([]string{ToolView}, []string{ToolEdit}, nil)))
}

// The test hook gates the tool in the workflow layer's catalog too, so every
// surface agrees; and the shipped catalog's gated set is the registry's.
func TestFeatureGated_CatalogAgrees(t *testing.T) {
	t.Run("shipped", func(t *testing.T) {
		want := map[string]string{}
		for name, f := range FeatureGatedTools() {
			want[name] = string(f)
		}
		assert.Equal(t, want, toolcatalog.FeatureGatedTools(), "run `go generate ./internal/llm/tools/`")
	})
	t.Run("under the test hook", func(t *testing.T) {
		gateForTest(t)
		feature, gated := toolcatalog.FeatureGated(gatedTool)
		assert.True(t, gated)
		assert.Equal(t, string(featuregate.GTM), feature)
	})
	_, gated := toolcatalog.FeatureGated(gatedTool)
	assert.False(t, gated, "the hook is undone when its test ends")
}

// Guards on the shipped gated map: a gated tool has no surface the capability
// set does not govern. Every one is server-placed, so no machine requirement
// or no-machine refusal ever names it. (Node exposure is governed by the gate
// check: TestFeatureGatedTools_NodeExposedOnlyBehindTheGateCheck.)
func TestFeatureGatedTools_HaveNoUngovernedSurface(t *testing.T) {
	registry := registryIndex()
	for name := range FeatureGatedTools() {
		_, registered := registry[name]
		assert.True(t, registered, "gated tool %q is not in the registry", name)
		placement, err := PlacementOf(name)
		require.NoError(t, err, name)
		assert.Equal(t, PlacementServer, placement, "gated tool %q is not server-placed", name)
		assert.False(t, NeedsMachine(name), "gated tool %q needs a machine", name)
	}
}

// nodeExposedGatedTools are the feature-gated tools an invoke_tool node may
// name. Gating never exposes a tool to nodes: each one here has its own,
// justified nodeExposedTools opt-in. Adding one is a deliberate change here
// and in node_exposure.go.
var nodeExposedGatedTools = map[string]bool{
	ToolRecordGtmReply: true,
	// The CRM sync workflow's steps (node_exposure.go).
	ToolPlanGtmCrmSetup: true, ToolListGtmCrmOutbox: true, ToolResolveGtmCrmStage: true, ToolAckGtmCrmSync: true,
	// The signal watcher's steps (node_exposure.go).
	ToolListGtmSignalMonitors: true, ToolFilterNewGtmSignals: true, ToolSaveGtmSignals: true, ToolListGtmSignals: true,
	ToolMarkGtmSignalsDigested: true, ToolGetGtmDraftingBrief: true,
	// The event finder's first and last steps (node_exposure.go).
	ToolGetGtmEventFinderConfig: true, ToolSaveGtmEvents: true, ToolParseGtmEventFeed: true,
	// The event calendar's read and note (node_exposure.go).
	ToolListGtmEvents: true, ToolSaveGtmEvent: true,
	// The blog publisher's step (node_exposure.go).
	ToolRunGtmBlogPublisher: true,
	// The ads-results workflow's step (node_exposure.go).
	ToolSyncGtmAdResults: true,
	// The work ledger and prospect keys (node_exposure.go).
	ToolClaimGtmWork: true, ToolFinishGtmWork: true, ToolFilterNewGtmProspects: true,
	// The blog publisher's step (node_exposure.go).
	ToolRecordGtmPublishPR: true,
	// A workflow's claim and its finally, and the reads (node_exposure.go).
	ToolClaimWorkTask: true, ToolFinishWorkClaim: true, ToolListWork: true, ToolGetWorkTask: true, ToolListWorkGoals: true,
}

// A node-exposed gated tool runs only behind the gate check: an invoke_tool
// node naming one asks the gate for the run's owner itself (fails closed,
// cached, a set offering that one tool), as call_llm does for a turn. This
// guard pins which gated tools are node-exposed; the entitled and
// not-entitled behaviour is handlers'
// TestInvokeTool_NodeExposedGatedToolRunsOnlyBehindTheGateCheck.
func TestFeatureGatedTools_NodeExposedOnlyBehindTheGateCheck(t *testing.T) {
	for name := range FeatureGatedTools() {
		assert.Equal(t, nodeExposedGatedTools[name], IsNodeExposedTool(name),
			"gated tool %q: node-exposed only when nodeExposedGatedTools names it", name)
		for _, exposure := range NodeExposedTools() {
			if exposure.Tool == name {
				assert.True(t, nodeExposedGatedTools[name], "gated tool %q is node-exposed", name)
			}
		}
	}
	for name := range nodeExposedGatedTools {
		_, gated := FeatureGatedTools()[name]
		assert.True(t, gated, "%q in nodeExposedGatedTools is not gated: remove it", name)
		assert.True(t, IsNodeExposedTool(name), "%q in nodeExposedGatedTools is not node-exposed: remove it", name)
	}
}

// A nil set is what a path that carries no capabilities sees, a batch that
// predates capability sets included. HidesTool on it does not panic: it hides
// every feature-gated tool, and hides no tool that is not gated.
func TestHidesTool_NilCapabilitiesHidesEveryGatedTool(t *testing.T) {
	GateToolForTest(t, gatedTool, featuregate.GTM)
	var none *Capabilities
	require.NotPanics(t, func() { none.HidesTool(gatedTool) })
	assert.True(t, none.HidesTool(gatedTool), "a nil set entitles nothing, so a gated tool is hidden")
	assert.False(t, none.HidesTool(ToolView), "a tool that is not gated is not hidden")
	assert.False(t, none.HidesTool(unknownTool), "a name outside the registry is not gated")
}

// gtmTools is every tool the shipped gated map puts behind GTM, sorted. It
// reads the map itself, not the test override, so a tool added to the map
// is held to the tag rule below the day it is added.
func gtmTools() []string {
	var names []string
	for name, f := range featureGatedTools {
		if f == featuregate.GTM {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Every GTM-gated tool carries the gtm tag, and only GTM-gated tools do:
// tag:gtm is exactly the GTM tool set, today's and any added later.
func TestGTMTag_IsExactlyTheGTMGatedTools(t *testing.T) {
	t.Parallel()
	gated := gtmTools()
	require.NotEmpty(t, gated)
	registry := registryIndex()
	for _, name := range gated {
		def, ok := registry[name]
		require.True(t, ok, "GTM-gated tool %q is not in the registry", name)
		assert.Contains(t, def.Tags, TagGTM, "GTM-gated tool %q does not carry the gtm tag", name)
	}
	for _, def := range GetToolRegistry() {
		if slices.Contains(def.Tags, TagGTM) {
			assert.Equal(t, featuregate.GTM, featureGatedTools[def.Name], "%q carries the gtm tag but is not GTM-gated", def.Name)
		}
	}
	assert.Contains(t, gated, ToolReadProductAnalytics)
	assert.Equal(t, []string{string(TagGTM)}, FeatureGatedTags())
}

// An entitled caller's tag:gtm loads every GTM tool, and a search for gtm
// lists them all (read_product_analytics through its tag).
func TestGTMTag_EntitledLoadsEveryGTMTool(t *testing.T) {
	t.Parallel()
	caps := entitledCaps(map[string]bool{string(featuregate.GTM): true}, []string{ToolView})
	assert.False(t, caps.HidesTag(TagGTM))
	assert.Contains(t, caps.KnownTags(), string(TagGTM))

	resp, err := (&loadToolTool{}).Execute(toolCtxWithCaps(t, caps), LoadToolParams{Name: "tag:gtm"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	loaded := grantsOf(t, resp)
	sort.Strings(loaded)
	assert.Equal(t, gtmTools(), loaded)

	var found []string
	for _, r := range SearchTools("gtm", caps) {
		found = append(found, r.Name)
	}
	sort.Strings(found)
	assert.Equal(t, gtmTools(), found)
}

// To a caller not entitled to GTM (or with no capability set at all) the gtm
// tag does not exist: tag:gtm answers exactly as an unknown tag does, the
// known-tag list it prints is the list without gtm, and a search finds
// nothing.
func TestGTMTag_NotEntitledIsAnUnknownTag(t *testing.T) {
	t.Parallel()
	var withoutGTM []string
	for tag := range TagDescriptions {
		// These callers are not entitled to work either.
		if tag != TagGTM && tag != TagWork {
			withoutGTM = append(withoutGTM, string(tag))
		}
	}
	sort.Strings(withoutGTM)

	for name, caps := range map[string]*Capabilities{
		"no entitlements":          entitledCaps(nil, []string{ToolView}),
		"another feature":          entitledCaps(map[string]bool{"other": true}, []string{ToolView}),
		"the feature, named false": entitledCaps(map[string]bool{string(featuregate.GTM): false}, []string{ToolView}),
		"no capability set":        LegacyCapabilities(false),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.True(t, caps.HidesTag(TagGTM))
			assert.Equal(t, withoutGTM, caps.KnownTags(), "the known tags are exactly those without gtm")

			ctx := toolCtxWithCaps(t, caps)
			gtm, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: "tag:gtm"})
			require.NoError(t, err)
			unknown, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Name: "tag:zz_no_such_tag"})
			require.NoError(t, err)
			assert.True(t, gtm.IsError)
			assert.Equal(t, strings.ReplaceAll(unknown.Content, "zz_no_such_tag", "gtm"), gtm.Content, "byte for byte the unknown tag's response")
			assert.Equal(t, "Unknown tag 'gtm'. Known tags: "+strings.Join(withoutGTM, ", ")+".", gtm.Content)
			assert.Empty(t, grantsOf(t, gtm))

			assert.Empty(t, SearchTools("gtm", caps), "a search for gtm finds nothing")
			search, err := (&loadToolTool{}).Execute(ctx, LoadToolParams{Query: "gtm"})
			require.NoError(t, err)
			assert.Equal(t, "No tools found matching 'gtm'.", search.Content)
		})
	}
}

// Hiding a tag needs every carrier hidden: a tag some ungated tool carries
// (readonly, which GTM reads also carry) and one no registry tool carries
// (mcp) are never hidden.
func TestHidesTag_OnlyATagOfHiddenTools(t *testing.T) {
	t.Parallel()
	var none *Capabilities
	assert.True(t, none.HidesTag(TagGTM))
	assert.False(t, none.HidesTag(TagReadOnly))
	assert.False(t, none.HidesTag(TagMCP))
	assert.False(t, none.HidesTag("zz_no_such_tag"), "an unknown tag has no carrier to hide")
}

// The workflow layer's generated vocabulary is the caller-blind one: the
// public list without gtm, and gtm among the gated tags.
func TestGTMTag_CatalogAgrees(t *testing.T) {
	t.Parallel()
	var named []string
	for tag := range TagDescriptions {
		if !TagHiddenWithoutCaller(tag) {
			named = append(named, string(tag))
		}
	}
	slices.Sort(named)
	assert.Equal(t, named, toolcatalog.Tags(), "run `go generate ./internal/llm/tools/`")
	for _, tag := range FeatureGatedTags() {
		assert.True(t, toolcatalog.FeatureGatedTag(tag), "run `go generate ./internal/llm/tools/`")
	}
	assert.False(t, toolcatalog.FeatureGatedTag(string(TagReadOnly)))
}

// A Public feature's tools (work) stay gated per caller, and the surfaces that
// know no caller, the tool docs and workflow validation, name them. A feature
// that is not Public (gtm) is hidden from both.
func TestHiddenWithoutCaller_PublicFeaturesAreNamed(t *testing.T) {
	t.Parallel()
	var none *Capabilities
	for name, f := range featureGatedTools {
		assert.Equal(t, !featuregate.IsPublic(f), HiddenWithoutCaller(name), name)
		assert.Equal(t, !featuregate.IsPublic(f), toolcatalog.HiddenWithoutCaller(name), "%s: run `go generate ./internal/llm/tools/`", name)
		assert.True(t, none.HidesTool(name), "%s is still refused to a caller with no entitlement", name)
	}
	assert.False(t, HiddenWithoutCaller(ToolClaimWorkTask))
	assert.False(t, HiddenWithoutCaller(ToolView))
	assert.False(t, TagHiddenWithoutCaller(TagWork))
	assert.True(t, TagHiddenWithoutCaller(TagGTM))
	assert.Contains(t, toolcatalog.Tags(), string(TagWork))
	assert.False(t, toolcatalog.FeatureGatedTag(string(TagWork)))
}
