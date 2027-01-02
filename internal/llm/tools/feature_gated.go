// Copyright (c) 2026 Reliant Labs
package tools

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
)

// featureGatedTools maps every tool that exists only for callers entitled to
// a feature to that feature, as connectionGated maps an integration's tools
// to its manifest. To anyone not entitled, a gated tool does not exist: it is
// not offered, loadable, searchable or advertised by load_tool, not loaded by
// a tag, not listed by CatalogService.ListTools or the public tool docs, not
// suggested by workflow validation, and a call to it is refused as an unknown
// tool. Whether a caller is entitled is decided per turn (call_llm asks
// featuregate.Gate) and carried on the capability set, never baked into the
// registry, which is built caller-blind.
//
// A Public feature's tools (featuregate.Public: tag:work) are gated the same
// way for every caller, but the surfaces that know no caller, the public tool
// docs and workflow validation, name them (HiddenWithoutCaller).
//
// The registry row of a gated tool is an ordinary one; only this map gates it.
// An integration whose manifest names a feature (IntegrationManifest.feature)
// gates all its tools the same way, without being listed here
// (builtinFeatureGated).
// toolcatalog carries a generated copy of its keys for the workflow layer,
// which cannot import this package.
var featureGatedTools = map[string]featuregate.Feature{
	// GTM (gtm_tools.go): every GTM tool, reads and send alike.
	ToolListGtmStrategies:        featuregate.GTM,
	ToolSaveGtmStrategy:          featuregate.GTM,
	ToolListGtmStrategyLibrary:   featuregate.GTM,
	ToolListGtmCampaigns:         featuregate.GTM,
	ToolSaveGtmCampaign:          featuregate.GTM,
	ToolListGtmCalendar:          featuregate.GTM,
	ToolSaveGtmItem:              featuregate.GTM,
	ToolListGtmChannels:          featuregate.GTM,
	ToolSaveGtmChannel:           featuregate.GTM,
	ToolGetGtmPositioning:        featuregate.GTM,
	ToolCheckGtmClaims:           featuregate.GTM,
	ToolReadProductAnalytics:     featuregate.GTM,
	ToolAttachGtmAsset:           featuregate.GTM,
	ToolSendGtmEmail:             featuregate.GTM,
	ToolSaveGtmPositioning:       featuregate.GTM,
	ToolListGtmFacts:             featuregate.GTM,
	ToolSaveGtmFact:              featuregate.GTM,
	ToolSaveGtmFirstPartySources: featuregate.GTM,
	ToolListGtmMetrics:           featuregate.GTM,
	ToolSaveGtmMetric:            featuregate.GTM,
	ToolLinkGtmWorkflow:          featuregate.GTM,
	ToolGetGtmWorkflowTemplate:   featuregate.GTM,
	// GTM outreach (gtm_outreach_tools.go).
	ToolListGtmCampaignSteps:  featuregate.GTM,
	ToolUpdateGtmCampaignStep: featuregate.GTM,
	ToolSaveGtmProspect:       featuregate.GTM,
	ToolListGtmProspects:      featuregate.GTM,
	ToolSetGtmProspectStatus:  featuregate.GTM,
	// GTM voice (gtm_voice_tools.go).
	ToolGetGtmDraftingBrief: featuregate.GTM,
	ToolGetGtmCampaignBrief: featuregate.GTM,
	ToolListGtmAngles:       featuregate.GTM,
	ToolSaveGtmAngle:        featuregate.GTM,
	// A sent email's stored thread (gtm_thread_tools.go).
	ToolGetGtmThread: featuregate.GTM,
	// The CRM sync (gtm_crm_tools.go).
	ToolListGtmCrmOutbox:   featuregate.GTM,
	ToolAckGtmCrmSync:      featuregate.GTM,
	ToolPlanGtmCrmSetup:    featuregate.GTM,
	ToolResolveGtmCrmStage: featuregate.GTM,
	// The reply watcher's step (gtm_reply_tools.go).
	ToolCreateGtmShareLink: featuregate.GTM,
	ToolRecordGtmReply:     featuregate.GTM,
	// Signals (gtm_signal_tools.go).
	ToolListGtmSignalMonitors:  featuregate.GTM,
	ToolFilterNewGtmSignals:    featuregate.GTM,
	ToolSaveGtmSignals:         featuregate.GTM,
	ToolListGtmSignals:         featuregate.GTM,
	ToolSaveGtmSignalMonitor:   featuregate.GTM,
	ToolMarkGtmSignalsDigested: featuregate.GTM,
	// Events (gtm_event_tools.go).
	ToolListGtmEvents:           featuregate.GTM,
	ToolSaveGtmEvent:            featuregate.GTM,
	ToolLinkGtmEventContact:     featuregate.GTM,
	ToolGetGtmEventFinderConfig: featuregate.GTM,
	ToolSaveGtmEvents:           featuregate.GTM,
	ToolParseGtmEventFeed:       featuregate.GTM,
	// The hosted blog publisher's step (gtm_blog_tools.go).
	ToolRunGtmBlogPublisher: featuregate.GTM,
	// GTM ads (gtm_ads_tools.go).
	ToolSaveGtmAdDraft:        featuregate.GTM,
	ToolListGtmAds:            featuregate.GTM,
	ToolSyncGtmAdResults:      featuregate.GTM,
	ToolClaimGtmWork:          featuregate.GTM,
	ToolFinishGtmWork:         featuregate.GTM,
	ToolFilterNewGtmProspects: featuregate.GTM,
	// The blog publisher's step (gtm_publish_pr_tools.go).
	ToolRecordGtmPublishPR: featuregate.GTM,
	// Shared tasks and goals (work_tools.go). featuregate.Work is Public.
	ToolListWork:        featuregate.Work,
	ToolGetWorkTask:     featuregate.Work,
	ToolSaveWorkTask:    featuregate.Work,
	ToolMoveWorkTask:    featuregate.Work,
	ToolCommentWorkTask: featuregate.Work,
	ToolLinkWorkTask:    featuregate.Work,
	ToolListWorkGoals:   featuregate.Work,
	ToolSaveWorkGoal:    featuregate.Work,
	ToolClaimWorkTask:   featuregate.Work,
	ToolFinishWorkClaim: featuregate.Work,
	// Waits (wait_tools.go), dark until featuregate.Wait is granted.
	ToolWaitFor:    featuregate.Wait,
	ToolListWaits:  featuregate.Wait,
	ToolCancelWait: featuregate.Wait,
}

// featureGatedOverride replaces featureGatedTools for the length of a test
// (GateToolForTest); nil uses the map.
var featureGatedOverride atomic.Pointer[map[string]featuregate.Feature]

func featureGated() map[string]featuregate.Feature {
	if m := featureGatedOverride.Load(); m != nil {
		return *m
	}
	return builtinFeatureGated()
}

var (
	builtinFeatureGatedOnce sync.Once
	builtinFeatureGatedMap  map[string]featuregate.Feature
)

// builtinFeatureGated is featureGatedTools plus every exposed tool of an
// integration whose manifest names a feature (IntegrationManifest.feature):
// such an integration exists only for callers entitled to it, so its tools
// are gated exactly as a GTM tool is.
func builtinFeatureGated() map[string]featuregate.Feature {
	builtinFeatureGatedOnce.Do(func() {
		var manifests []*reliantv1.IntegrationManifest
		// No catalog means no integration tools in the registry either.
		if cat, err := catalog.Builtin(); err == nil {
			manifests = cat.Manifests()
		}
		builtinFeatureGatedMap = withManifestFeatures(featureGatedTools, manifests)
	})
	return builtinFeatureGatedMap
}

// withManifestFeatures is a copy of gated plus every exposed tool of each
// manifest that names a feature, gated behind it.
func withManifestFeatures(gated map[string]featuregate.Feature, manifests []*reliantv1.IntegrationManifest) map[string]featuregate.Feature {
	out := make(map[string]featuregate.Feature, len(gated))
	for name, f := range gated {
		out[name] = f
	}
	for _, m := range manifests {
		if m.GetFeature() == "" {
			continue
		}
		for _, a := range m.GetActions() {
			if a.GetTool().GetExpose() {
				out[manifest.ToolName(m, a)] = featuregate.Feature(m.GetFeature())
			}
		}
	}
	return out
}

// FeatureGate reports the feature a tool is gated behind, if it is gated. A
// manifest gates only its own tools, so the answer for a built-in or an MCP tool
// needs no catalog.
func FeatureGate(name string) (featuregate.Feature, bool) {
	if featureGatedOverride.Load() == nil && (IsBuiltinTool(name) || strings.HasPrefix(name, MCPToolPrefix)) {
		f, gated := featureGatedTools[name]
		return f, gated
	}
	f, gated := featureGated()[name]
	return f, gated
}

// FeatureGatedTools is every gated tool name with its feature, a copy.
func FeatureGatedTools() map[string]featuregate.Feature {
	out := make(map[string]featuregate.Feature, len(featureGated()))
	for name, f := range featureGated() {
		out[name] = f
	}
	return out
}

// ReachedGatedFeatures lists, sorted, the features of the gated tools a
// declaration can reach at all — preloaded, loadable, or anything when it may
// load anything. These are the features worth asking the gate about; a
// declaration that reaches none never asks.
func ReachedGatedFeatures(access ToolAccess) []featuregate.Feature {
	seen := map[featuregate.Feature]bool{}
	for name, f := range featureGated() {
		if seen[f] {
			continue
		}
		if access.LoadableAll || containsName(access.Preloaded, name) || containsName(access.Loadable, name) {
			seen[f] = true
		}
	}
	out := make([]featuregate.Feature, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// GateToolForTest gates the registry tool name behind f for the length of a
// test, here and in toolcatalog, so the gating machinery can be tested on a
// tool whose tags and placement the test picks. It swaps
// process-wide state, so the test that calls it must not run in parallel.
func GateToolForTest(tb testing.TB, name string, f featuregate.Feature) {
	tb.Helper()
	next := FeatureGatedTools()
	next[name] = f
	prev := featureGatedOverride.Load()
	featureGatedOverride.Store(&next)
	tb.Cleanup(func() { featureGatedOverride.Store(prev) })
	toolcatalog.GateForTest(tb, name, string(f))
}

// entitledTo reports whether the set names feature f as entitled.
func (c *Capabilities) entitledTo(f featuregate.Feature) bool {
	return c != nil && containsSorted(c.EntitledFeatures, string(f))
}

// notEntitled reports whether name is a gated tool whose feature the set does
// not entitle.
func (c *Capabilities) notEntitled(name string) bool {
	f, gated := FeatureGate(name)
	return gated && !c.entitledTo(f)
}

// HidesTool reports whether name is a feature-gated tool this set does not
// entitle, so that to its caller the tool does not exist. A nil set (a batch
// that predates capability sets, or a path that carries none) entitles
// nothing, so it hides every gated tool.
func (c *Capabilities) HidesTool(name string) bool { return c.notEntitled(name) }

// HidesTag reports whether tag is, for this set's caller, not a tag at all:
// some registry tool carries it and every one that does is a feature-gated
// tool the set does not entitle (HidesTool). Such a tag is answered as an
// unknown tag and never listed among the known ones, so a tag made of gated
// tools (tag:gtm) is exactly as absent as the tools are. A tag with no
// registry carrier (tag:mcp) or with any tool the caller has is never
// hidden. A nil set entitles nothing. A surface that knows no caller asks
// TagHiddenWithoutCaller instead.
func (c *Capabilities) HidesTag(tag ToolTag) bool {
	carried := false
	for _, def := range GetToolRegistry() {
		if !slices.Contains(def.Tags, tag) {
			continue
		}
		if !c.HidesTool(def.Name) {
			return false
		}
		carried = true
	}
	return carried
}

// KnownTags is the tag vocabulary as this set's caller may see it: every
// TagDescriptions tag the set does not hide (HidesTag), sorted.
func (c *Capabilities) KnownTags() []string {
	known := make([]string, 0, len(TagDescriptions))
	for tag := range TagDescriptions {
		if !c.HidesTag(tag) {
			known = append(known, string(tag))
		}
	}
	sort.Strings(known)
	return known
}

// HiddenWithoutCaller reports whether a surface that knows no caller (the
// public tool docs, workflow validation, a message anyone may read) leaves out
// the tool name: it is gated behind a feature that is not Public. It says
// nothing about who may run the tool; that is HidesTool.
func HiddenWithoutCaller(name string) bool {
	f, gated := FeatureGate(name)
	return gated && !featuregate.IsPublic(f)
}

// TagHiddenWithoutCaller is HiddenWithoutCaller of a tag: some registry tool
// carries it and every one that does is hidden.
func TagHiddenWithoutCaller(tag ToolTag) bool {
	public := &Capabilities{}
	for _, f := range featuregate.Public {
		public.EntitledFeatures = append(public.EntitledFeatures, string(f))
	}
	slices.Sort(public.EntitledFeatures)
	return public.HidesTag(tag)
}

// FeatureGatedTags lists, sorted, the tags a surface that knows no caller
// never names (TagHiddenWithoutCaller).
func FeatureGatedTags() []string {
	var gated []string
	for tag := range TagDescriptions {
		if TagHiddenWithoutCaller(tag) {
			gated = append(gated, string(tag))
		}
	}
	sort.Strings(gated)
	return gated
}

// entitledFeatureNames is the sorted names of the features in, true only.
func entitledFeatureNames(in map[string]bool) []string {
	var names []string
	for name, entitled := range in {
		if entitled && name != "" {
			names = append(names, name)
		}
	}
	return sortedUnique(names)
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
