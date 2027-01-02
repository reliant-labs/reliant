// Copyright (c) 2025 Reliant Labs
package tools

import (
	"maps"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Tool name constants
const (
	// File tools
	ToolView           = "view"
	ToolWrite          = "write"
	ToolEdit           = "edit"
	ToolFindReplace    = "find_replace"
	ToolReadAttachment = "read_attachment"
	ToolSaveAttachment = "save_attachment"
	ToolPresentImage   = "present_image"
	ToolAttachFile     = "attach_file"

	// Execution tools
	// Note: the shell tool's own name is ShellToolName, in shell_platform.go.
	// It is one static name on every platform; the daemon's OS selects the
	// tool's DESCRIPTION at request time, not its name.
	ToolShellList   = "shell_list"
	ToolShellOutput = "shell_output"
	ToolShellWait   = "shell_wait"
	ToolShellKill   = "shell_kill"

	// Test tools
	ToolProveTest = ProveTestToolName

	// Network tools
	ToolFetch     = "fetch"
	ToolWebSearch = "websearch"

	// Media tools
	ToolGenerateImage = "generate_image"
	ToolGenerateVideo = "generate_video"

	// Planning tools
	ToolCreatePlan = "create_plan"
	ToolUpdatePlan = "update_plan"
	ToolGetPlan    = "get_plan"

	// Task tools
	ToolListTasks        = "list_tasks"
	ToolAddTask          = "add_task"
	ToolUpdateTask       = "update_task"
	ToolCreateSubtask    = "create_subtask"
	ToolAddDependency    = "add_dependency"
	ToolRemoveDependency = "remove_dependency"
	ToolListReadyTasks   = "list_ready_tasks"

	// Analysis tools
	ToolProjectAnalyzer = "project_analyzer"
	ToolSourcegraph     = "sourcegraph"
	ToolCodeContext     = "code_context"

	// Build tools
	ToolBuild = "build"

	// State tools
	ToolStateTransition = "state_transition"

	// Agent tools (v2)
	ToolAgent = "agent"

	// Spawn observability/messaging/control tools
	ToolSpawnStatus = "spawn_status"
	ToolSpawnSend   = "spawn_send"
	ToolSpawnStop   = "spawn_stop"

	// Run-management tools: start and manage OTHER top-level runs the user owns
	ToolStartRun   = "start_run"
	ToolListRuns   = "list_runs"
	ToolListInbox  = "list_inbox"
	ToolGetRun     = "get_run"
	ToolControlRun = "control_run"
	ToolSendToRun  = "send_to_run"

	// Worktree tools
	ToolWorktree = "worktree"

	// Note tools
	ToolNotes = "notes"

	// Skill tools
	ToolSkill    = "skill"
	ToolLoadTool = "load_tool"

	// Code manipulation tools
	ToolMoveCode = "move_code"

	// Recommendations tools
	ToolSaveRecommendations = "save_recommendations"

	// Metadata tools
	ToolMetadataWriter = "metadata_writer"

	// Component tools
	ToolComponentLibrary = "component_library"

	// Workflow editing tools
	ToolCreateWorkflow = "create_workflow"
	ToolEditWorkflow   = "edit_workflow"
	ToolWriteWorkflow  = "write_workflow"

	// Workflow discovery tools
	ToolGetSchema              = "get_schema"
	ToolGetCELReference        = "get_cel_reference"
	ToolCELEval                = "cel_eval"
	ToolListWorkflows          = "list_workflows"
	ToolGetWorkflow            = "get_workflow"
	ToolGetWorkflowSuggestions = "get_workflow_suggestions"
	ToolListPresets            = "list_presets"
	ToolGetPreset              = "get_preset"

	// Integration discovery tools
	ToolSearchIntegrations   = "search_integrations"
	ToolGetIntegrationSchema = "get_integration_schema"

	// Activation mutations require an interactive owner approval. These
	// constants are the read/manual-fire half; activation_tools.go owns writes.
	// draft_automation only proposes a draft for review in the app.
	ToolListTriggers      = "list_triggers"
	ToolFireTrigger       = "fire_trigger"
	ToolListTriggerEvents = "list_trigger_events"
	ToolDraftAutomation   = "draft_automation"

	// Scenario tools
	ToolListScenarios  = "list_scenarios"
	ToolViewScenario   = "view_scenario"
	ToolEditScenario   = "edit_scenario"
	ToolWriteScenario  = "write_scenario"
	ToolDeleteScenario = "delete_scenario"
	ToolRunScenario    = "run_scenario"

	// Interaction tools
	ToolAskUser = "ask_user"
	// ToolListPendingQuestions and ToolWithdrawQuestion are ask_user's read
	// and retract sides, scoped to the caller's thread subtree.
	ToolListPendingQuestions = ListPendingQuestionsToolName
	ToolWithdrawQuestion     = WithdrawQuestionToolName

	// ToolRequestMachine offers the user a machine from a chat that has none.
	// Reachable only in a run with no machine (OnlyWithoutMachine; enforced by
	// the capability resolver).
	ToolRequestMachine = "request_machine"

	// ToolWaitForMachine blocks until the run's machine reconnects. Handed
	// to every run whose tools reach a remote machine (call_llm's
	// withWaitForMachine), and meaningless in a run with no machine.
	ToolWaitForMachine = "wait_for_machine"
)

// Placement says where a tool or MCP server may execute. See PlacementOf.
type Placement string

const (
	// PlacementDaemon means the tool needs daemon primitives (filesystem, shell, git).
	// RemoteExecutor ships the whole call to the run's daemon.
	PlacementDaemon Placement = "daemon"

	// PlacementServer means the tool only needs the database/repo.
	// It runs entirely on the server with no daemon interaction.
	PlacementServer Placement = "server"

	// PlacementAny means the tool has no special requirements.
	// It can run on either side (e.g., network-only tools like websearch).
	// RemoteExecutor runs it on the server, whether or not the run has a daemon.
	PlacementAny Placement = "any"

	// PlacementPreferDaemon is a tool implemented on BOTH sides that should run
	// on the run's machine when there is one, and on the server when there is
	// not. It is the primitive for work that is safer or more faithful off the
	// shared worker (user-steered network egress: fetch) but that a run without
	// a machine must still be able to do.
	//
	// Where it runs (RemoteExecutor.executePreferDaemon):
	//   - daemon: the run has a machine (not a no-machine run) and the executor
	//     has a daemon router. The call is dispatched exactly like a
	//     PlacementDaemon tool.
	//   - server: the run has no machine (nomachine.Is) or there is no router.
	//     The tool then runs in the worker like a PlacementAny tool.
	//
	// When dispatch to the daemon fails the call is run on the server instead of
	// being failed, so the conversation keeps going. A dispatch failure is one
	// where no answer from the tool came back: the daemon is disconnected,
	// suspended or still starting, the request did not complete a round trip
	// (IsTransportErrorCode), or the daemon does not know the tool (version
	// skew, TOOL_NOT_FOUND). The attempt does NOT wait for a disconnected
	// daemon to reconnect (a server fallback exists, so waiting buys nothing),
	// and is NOT retried on the server when the call was abandoned (context
	// done). A tool that ran on the daemon and reported its own failure is
	// returned as that failure: it is an answer, not a dispatch failure.
	// Because a DAEMON_INTERRUPTED call may already have run on the daemon, only
	// declare this placement for tools that are safe to run twice (reads).
	//
	// The result has the same shape either way: the tool's code is the same on
	// both sides, so Content, Metadata and error codes are identical for the
	// same input. Where the call actually ran is reported out of band:
	// ToolResult.ExecutedAt, the PlacementMetadataKey ("_placement") entry in
	// object-shaped Metadata, and the reliant_tool_placement_total metric.
	//
	// A tool declares it by putting PlacementPreferDaemon in its registry row:
	// nothing in the executor, the daemon runtime or the capability lists
	// branches on a tool name. The tool must be constructible by the daemon's
	// ToolsFactory (the same registry), need no server-only dependency
	// (database, vault, NATS, a connection's credentials) and apply its own
	// limits, since they travel with the code. Its network policy is chosen by
	// the process that executes it (ToolsOptions.FetchNetwork on the daemon,
	// netguard.ForDeployment on the server).
	//
	// Network reach on the daemon (fetch, the first user): fetch is usually
	// auto-approved and fetched content can steer the next fetch, so the
	// daemon's policy (FetchNetwork, daemonruntime.fetchNetwork) is:
	//   - link-local and cloud-metadata destinations (169.254.0.0/16, fe80::/10,
	//     the metadata hostnames, fd00:ec2::254, ...) are refused on every
	//     daemon, with no setting that unblocks them;
	//   - loopback and private ranges are refused by default, local daemons
	//     included. A user opts in with RELIANT_FETCH_ALLOW_PRIVATE_NETWORK=true
	//     (DaemonConfig.fetch_allow_private_network), and a refused fetch names
	//     that setting in its non-fatal tool error;
	//   - a managed daemon stays strict whatever that setting says.
	//
	// Rate on the daemon: the server's egress limiter (internal/egresslimit)
	// wraps only server-executed calls, so the daemon bounds its own
	// (toolexec.LocalToolExecutor.SetEgressLimiter; daemonruntime.daemonEgressLimits):
	// the server's defaults on a managed daemon, a higher user-configurable
	// ceiling on a local one. A call over it returns the same EGRESS_RATE_LIMITED
	// result and is not retried on the server. It is an abuse brake for a
	// well-behaved daemon, not a security boundary.
	//
	// It does not need the user's machine: NeedsMachine is false and static
	// preflight does not treat it as daemon-bound, so a no-machine run is
	// still offered the tool.
	PlacementPreferDaemon Placement = "prefer-daemon"
)

// ToolTag is a label a workflow can name to reach a group of tools at once.
// A tool may carry several.
//
// TAGS CLASSIFY. THEY DO NOT APPLY THEMSELVES. A workflow gets a tag's tools
// because it named the tag — never because the engine decided the tag was a
// sensible starting point. That rule is what keeps this registry usable by
// more than one product, and it is worth stating because the alternative was
// shipped and broke everything: `default` was auto-reachable and became the
// implicit answer to "what tools does an agent get", which is a question only
// a product can answer.
//
// Two kinds of tag live here, and the difference is in the name.
//
// DESCRIPTIVE tags are facts about a tool: it touches files, it runs a
// process, it makes network calls. They are bare (`file`, `shell`, `web`) and
// are true regardless of what is being built. Any product, and any future
// catalog of a thousand third-party tools, can classify against them.
//
// CURATED tags are somebody's opinion about which tools go together for a
// particular kind of work. They carry a namespace (`coding:default`,
// `coding:plan`) so that reading one tells you whose opinion it is. The
// namespace is the honest part: it admits the bundle is a product's editorial
// choice rather than a property of the tools, and it leaves room for the next
// bundle — `support:default`, `ops:default` — without either pretending to be
// THE default.
//
// A curated tag is still just a name. `tag:coding:default` grants exactly
// what a workflow that lists it asked for, the same as `tag:file` does.
type ToolTag string

const (
	// Descriptive — properties of the tool itself.
	TagReadOnly  ToolTag = "readonly"  // Does not modify files/code
	TagFile      ToolTag = "file"      // File operations
	TagSearch    ToolTag = "search"    // Search operations
	TagExecution ToolTag = "execution" // Command execution
	TagShell     ToolTag = "shell"     // Shell tools (bash on Unix, powershell on Windows)
	TagWeb       ToolTag = "web"       // Web operations
	TagPlanning  ToolTag = "planning"  // Planning and task management tools
	TagAnalysis  ToolTag = "analysis"  // Analysis tools
	TagWorkflow  ToolTag = "workflow"  // Workflow builder tools
	TagMCP       ToolTag = "mcp"       // All MCP tools
	TagMedia     ToolTag = "media"     // Media generation (images, and later audio/video)
	TagRuns      ToolTag = "runs"      // Start and manage other top-level runs the user owns
	// TagGTM marks every GTM tool (feature_gated.go). Like its tools it is
	// feature-gated: to a caller not entitled to GTM it is not a tag at all
	// (Capabilities.HidesTag), so it is never listed among the known tags.
	TagGTM ToolTag = "gtm"
	// TagWork marks the tools over an org's shared tasks and goals
	// (work_tools.go). Feature-gated like them, and so no tag at all to a
	// caller not entitled to work.
	TagWork ToolTag = "work"
	// TagMemory marks the memory tools (memory_tools.go): recall, remember
	// and revise_memory over internal/memory. A thread that excludes ambient
	// memory is not handed them (Capabilities.ExcludeAmbientMemory).
	TagMemory ToolTag = "memory"
	// TagIntegration (integration_tools.go) marks tools generated from integration manifests.

	// Curated — a product's editorial bundles. Namespaced so no bundle can
	// masquerade as a universal default. Named explicitly or not granted.
	TagCodingDefault ToolTag = "coding:default" // The coding agent's starting bundle
	TagCodingPlan    ToolTag = "coding:plan"    // Safe for the coding agent's plan mode
	// TagCodingCore is the part of coding:default a coding agent uses on most
	// turns, for a node that can load the rest on demand (loadable_tools
	// "*", as the builtin agent declares). Every tool in it is also in
	// coding:default, which is unchanged: a workflow that names
	// coding:default and nothing loadable still gets every tool it always
	// had. The rest of coding:default costs ~45KB of tool schema in every
	// turn while most turns never call it — see the comment on each tool.
	TagCodingCore ToolTag = "coding:core"
)

// TagDescriptions is what a tag means, for anything that presents the tag
// vocabulary to a human — the generated tool reference, and any future tool
// browser that has to make sense of a catalog far larger than this one.
//
// It lives beside the constants because the alternative was a second list in
// the doc generator, which drifted exactly as you would expect: it had gone
// stale on `readonly` (still advertising it as "safe for planning mode", a
// guarantee the removed readonly tier never actually delivered) and had never
// heard of `media` at all. TestTagDescriptionsAreComplete keeps this honest.
var TagDescriptions = map[ToolTag]string{
	TagReadOnly:    "Does not modify files or code",
	TagFile:        "File operations",
	TagSearch:      "Search operations",
	TagExecution:   "Command execution",
	TagShell:       "Shell tools (bash on Unix, powershell on Windows)",
	TagWeb:         "Web operations",
	TagPlanning:    "Planning and task management tools",
	TagAnalysis:    "Analysis tools",
	TagWorkflow:    "Workflow builder tools",
	TagMCP:         "Every tool from the chat's connected MCP servers",
	TagMedia:       "Media generation (images, and later audio/video)",
	TagRuns:        "Start, inspect, control and message other top-level runs the user owns",
	TagGTM:         "The go-to-market workspace: ideas, strategies, campaigns, calendar, channels, positioning, claims, analytics and email",
	TagWork:        "The organization's shared tasks and goals: list, read, change, move, comment, link and claim them (not a chat's private plan)",
	TagIntegration: "Actions from integration manifests, exposed as agent tools",
	TagMemory:      "Reliant's memory: recall facts and past chats, remember new facts, revise them",

	TagCodingDefault: "The coding agent's starting bundle — one product's editorial grouping, granted only when named",
	TagCodingPlan:    "Tools the coding agent's plan mode starts with",
	TagCodingCore:    "The part of coding:default a coding agent uses on most turns; for a node that loads the rest on demand",
}

// ToolDefinition defines a tool's factory function and metadata
type ToolDefinition struct {
	Name      string
	Factory   func(f *ToolsFactory) Tool
	Tags      []ToolTag
	Placement Placement // Where this tool executes

	// Preemptable means a call may be cut short when a message arrives for
	// the calling thread — from the user, a parent, or a sub-agent — so the
	// agent reads it now instead of after the call finishes on its own. The
	// run also cuts it short when a continue-as-new handoff waits on it
	// (workflow/runtime/wait_release.go, which lists these tools by name).
	//
	// It is for calls that WAIT, and it is a promise the tool makes: cutting
	// the call short loses nothing. A preemptable tool must have no side
	// effects (so it must also be TagReadOnly), and when its context is
	// cancelled it must answer promptly with a real result describing where
	// things stand — "still running, call again" — not an error. execute_tools
	// does the rest; see armPreemption there.
	Preemptable bool
}

// DeprecatedTool is a registry tool's deprecation: the text that names what
// replaces it ("Use gmail__send_message."), or "" when it is not deprecated.
// An integration manifest sets it per action (ToolSpec.deprecated).
//
// A DEPRECATED TOOL LEAVES EVERY GROUP AND KEEPS EVERY NAME. A tag, a glob or
// "*" in a tools or loadable_tools list does not reach it (ExpandToolFilter,
// ResolveToolAccess), and neither do load_tool's advertised list
// (Capabilities.Deferred), its search (SearchTools) or load_tool(name="tag:X").
// A list that names it exactly still gets it — preloaded, or loadable by that
// name — so a workflow written before the deprecation keeps the tool it chose
// (semver v1), while an agent that reaches tools by group is shown only the
// replacement. It is a lookup rather than a ToolDefinition field because the
// registry's rows are positional.
func DeprecatedTool(name string) string {
	return deprecatedTools()[name]
}

// deprecatedOverride replaces the catalog's deprecated tools for the length
// of a test (DeprecateToolForTest); nil uses the catalog's.
var deprecatedOverride atomic.Pointer[map[string]string]

func deprecatedTools() map[string]string {
	if m := deprecatedOverride.Load(); m != nil {
		return *m
	}
	return deprecatedIntegrationTools()
}

// DeprecateToolForTest deprecates the registry tool name with text for the
// length of a test, so the deprecation rules can be tested on a tool the test
// picks before any manifest deprecates one. It swaps process-wide state, so
// the test that calls it must not run in parallel.
func DeprecateToolForTest(tb testing.TB, name, text string) {
	tb.Helper()
	next := maps.Clone(deprecatedTools())
	if next == nil {
		next = map[string]string{}
	}
	next[name] = text
	prev := deprecatedOverride.Load()
	deprecatedOverride.Store(&next)
	tb.Cleanup(func() { deprecatedOverride.Store(prev) })
}

// SpawnFilterConfig represents a spawn tool configuration parsed from tool_filter.
// Syntax: spawn:workflow(preset1,preset2)
// Example: spawn:builtin://agent(general,researcher)
type SpawnFilterConfig struct {
	Workflow string   // Workflow to spawn (e.g., "builtin://agent")
	Presets  []string // Presets to enable (e.g., ["general", "researcher"])
}

// ToolFilterResult contains the expanded tool names and any spawn configurations.
type ToolFilterResult struct {
	ToolNames    []string            // Expanded tool names
	SpawnConfigs []SpawnFilterConfig // Spawn configurations parsed from filter
}

// ExpandToolFilterWithSpawn expands a tool filter and extracts spawn configurations.
// This is the preferred method when spawn configs are needed.
//
// Supported filter syntax:
//   - tag:X - Expands to all tools with that tag (e.g., "tag:file", "tag:readonly")
//   - glob patterns - Matches tool names (e.g., "mcp_*", "*search")
//   - !name - Excludes a specific tool (must come after inclusions)
//   - plain names - Direct tool names (e.g., "shell", "view")
//   - spawn:workflow(preset1,preset2) - Spawn tool configuration
//
// Examples:
//   - ["tag:coding:default", "spawn:builtin://agent(general,researcher)"] -> Default tools + agent spawn
//   - ["tag:core", "spawn:builtin://agent()"] -> Core tools, spawn disabled (empty presets)
func ExpandToolFilterWithSpawn(filter []string, mcpToolNames []string) ToolFilterResult {
	result := ToolFilterResult{
		ToolNames:    []string{},
		SpawnConfigs: []SpawnFilterConfig{},
	}

	if len(filter) == 0 {
		return result
	}

	// Separate spawn configs and special tools from regular filter items
	var regularFilter []string
	for _, spec := range filter {
		if strings.HasPrefix(spec, "spawn:") {
			if spawnConfig := parseSpawnFilter(spec); spawnConfig != nil {
				result.SpawnConfigs = append(result.SpawnConfigs, *spawnConfig)
			}
		} else {
			regularFilter = append(regularFilter, spec)
		}
	}

	// Expand regular filter items
	result.ToolNames = ExpandToolFilter(regularFilter, mcpToolNames)
	return result
}

// ParseSpawnEntry parses a spawn entry specification.
// Format: spawn:workflow(preset1,preset2)
// Returns nil if the format is invalid or presets are empty (spawn disabled).
// Exported for use by the call_llm handler when reading from tools_config.spawn.
func ParseSpawnEntry(spec string) *SpawnFilterConfig {
	return parseSpawnFilter(spec)
}

// parseSpawnFilter parses a spawn filter specification.
// Format: spawn:workflow(preset1,preset2)
// Returns nil if the format is invalid or presets are empty (spawn disabled).
func parseSpawnFilter(spec string) *SpawnFilterConfig {
	// Remove "spawn:" prefix
	rest := strings.TrimPrefix(spec, "spawn:")
	if rest == spec {
		return nil // No prefix found
	}

	// Find the opening parenthesis
	parenIdx := strings.Index(rest, "(")
	if parenIdx == -1 {
		// No presets specified - treat as spawn disabled
		return nil
	}

	workflow := rest[:parenIdx]
	if workflow == "" {
		return nil // Empty workflow
	}

	// Extract presets from within parentheses
	if !strings.HasSuffix(rest, ")") {
		return nil // Malformed - no closing paren
	}

	presetsStr := rest[parenIdx+1 : len(rest)-1]
	if presetsStr == "" {
		// Empty presets - spawn disabled
		return nil
	}

	// Split presets by comma and trim whitespace
	presetParts := strings.Split(presetsStr, ",")
	var presets []string
	for _, p := range presetParts {
		p = strings.TrimSpace(p)
		if p != "" {
			presets = append(presets, p)
		}
	}

	if len(presets) == 0 {
		return nil // No valid presets
	}

	return &SpawnFilterConfig{
		Workflow: workflow,
		Presets:  presets,
	}
}

// ExpandToolFilter expands a tool filter that may contain tags and patterns
// into a concrete list of tool names.
//
// NOTE: This function ignores spawn: entries. Use ExpandToolFilterWithSpawn
// if you need spawn configuration support.
//
// Supported filter syntax:
//   - tag:X - Expands to all tools with that tag (e.g., "tag:file", "tag:readonly")
//   - glob patterns - Matches tool names (e.g., "mcp_*", "*search")
//   - !name - Excludes a specific tool (must come after inclusions)
//   - plain names - Direct tool names (e.g., "shell", "view")
//
// A tag or glob does not include a deprecated tool (DeprecatedTool); its
// plain name does.
//
// Examples:
//   - ["tag:coding:default"] -> All default tools
//   - ["tag:file", "tag:shell"] -> File tools + shell (platform-specific)
//   - ["tag:coding:default", "!tag:shell"] -> Default tools minus shell
//   - ["tag:readonly", "tag:mcp"] -> All read-only and MCP tools (for planning mode)
//   - ["mcp__serena__*"] -> All Serena MCP tools
func ExpandToolFilter(filter []string, mcpToolNames []string) []string {
	// Empty filter means no tools - workflows should explicitly set defaults
	if len(filter) == 0 {
		return []string{}
	}

	registry := GetToolRegistry()

	// Build tag indexes. A tag or glob that INCLUDES never reaches a
	// deprecated tool (DeprecatedTool); only its exact name does. An
	// exclusion still removes it — `!tag:integration` beside its name drops
	// it, as it did before the deprecation — so excludeIndex keeps every tool.
	tagIndex := make(map[ToolTag][]string)
	excludeIndex := make(map[ToolTag][]string)
	for _, def := range registry {
		deprecated := DeprecatedTool(def.Name) != ""
		for _, tag := range def.Tags {
			excludeIndex[tag] = append(excludeIndex[tag], def.Name)
			if !deprecated {
				tagIndex[tag] = append(tagIndex[tag], def.Name)
			}
		}
	}

	// Special handling for tag:mcp - use actual MCP tool names
	tagIndex[TagMCP] = mcpToolNames
	excludeIndex[TagMCP] = mcpToolNames

	included := make(map[string]bool)
	excluded := make(map[string]bool)

	for _, spec := range filter {
		// Skip spawn: entries - handled by ExpandToolFilterWithSpawn
		if strings.HasPrefix(spec, "spawn:") {
			continue
		}

		// Handle exclusions (must come after inclusions)
		if len(spec) > 0 && spec[0] == '!' {
			excludeName := spec[1:]

			// Handle !tag:X syntax - expand tag to tool names
			if len(excludeName) > 4 && excludeName[:4] == "tag:" {
				tagName := ToolTag(excludeName[4:])
				if tools, ok := excludeIndex[tagName]; ok {
					for _, name := range tools {
						excluded[name] = true
					}
				}
			} else {
				excluded[excludeName] = true
			}
			continue
		}

		// Handle tag:X syntax
		if len(spec) > 4 && spec[:4] == "tag:" {
			tagName := ToolTag(spec[4:])
			if tools, ok := tagIndex[tagName]; ok {
				for _, name := range tools {
					included[name] = true
				}
			}
			continue
		}

		// Handle glob patterns
		if containsGlobChars(spec) {
			// Match against registry tools, but for deprecated ones
			for _, def := range registry {
				if matchGlob(spec, def.Name) && DeprecatedTool(def.Name) == "" {
					included[def.Name] = true
				}
			}
			// Match against MCP tools
			for _, mcpName := range mcpToolNames {
				if matchGlob(spec, mcpName) {
					included[mcpName] = true
				}
			}
			continue
		}

		// Plain tool name
		included[spec] = true
	}

	// Apply exclusions
	for name := range excluded {
		delete(included, name)
		// Also handle glob exclusions
		if containsGlobChars(name) {
			for includedName := range included {
				if matchGlob(name, includedName) {
					delete(included, includedName)
				}
			}
		}
	}

	// Convert to slice
	result := make([]string, 0, len(included))
	for name := range included {
		result = append(result, name)
	}

	return result
}

// containsGlobChars checks if a string contains glob pattern characters
func containsGlobChars(s string) bool {
	return strings.ContainsAny(s, "*?[]")
}

// matchGlob performs simple glob pattern matching
// Supports * (match any sequence) and ? (match single char)
func matchGlob(pattern, name string) bool {
	// Simple implementation - convert to regexp
	// * -> .*
	// ? -> .
	// Escape other special chars
	regexPattern := "^"
	for _, ch := range pattern {
		switch ch {
		case '*':
			regexPattern += ".*"
		case '?':
			regexPattern += "."
		case '.', '+', '(', ')', '[', ']', '{', '}', '^', '$', '|', '\\':
			regexPattern += "\\" + string(ch)
		default:
			regexPattern += string(ch)
		}
	}
	regexPattern += "$"

	matched, _ := regexp.MatchString(regexPattern, name)
	return matched
}

// GetToolRegistry returns all tool definitions: the built-in tools, then the
// integrations'. The first call loads the integration catalog, which takes most
// of a second and 12 MiB. A daemon needs it neither at its start nor to look up
// a tool that is no integration's (toolDefinition); only a tool that reads the
// whole registry (load_tool) or the catalog itself loads it there.
func GetToolRegistry() []ToolDefinition {
	return append(builtinToolDefinitions(), integrationToolDefinitions()...)
}

// toolDefinition is name's registry entry. Only a name that is no built-in
// tool's and no MCP tool's loads the integration catalog.
func toolDefinition(name string) (ToolDefinition, bool) {
	defs := builtinToolDefinitions
	if !IsBuiltinTool(name) {
		if strings.HasPrefix(name, MCPToolPrefix) {
			return ToolDefinition{}, false
		}
		defs = integrationToolDefinitions
	}
	for _, def := range defs() {
		if def.Name == name {
			return def, true
		}
	}
	return ToolDefinition{}, false
}

var (
	builtinToolNamesOnce sync.Once
	builtinToolNames     map[string]bool
)

// IsBuiltinTool reports whether name is a registry tool that is not an
// integration's.
func IsBuiltinTool(name string) bool {
	builtinToolNamesOnce.Do(func() {
		builtinToolNames = map[string]bool{}
		for _, def := range builtinToolDefinitions() {
			builtinToolNames[def.Name] = true
		}
	})
	return builtinToolNames[name]
}

// builtinToolDefinitions is the registry without the integrations' tools.
func builtinToolDefinitions() []ToolDefinition {
	// Columns: name, factory, tags, placement, preemptable.
	tools := []ToolDefinition{
		// File tools
		{ToolView, (*ToolsFactory).View, []ToolTag{TagFile, TagReadOnly, TagCodingPlan, TagCodingDefault, TagCodingCore}, PlacementAny, false},
		{ToolReadAttachment, (*ToolsFactory).ReadAttachment, []ToolTag{TagFile, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		// TagCodingDefault, unlike generate_image. The argument that keeps
		// generate_image out of every workflow is cost: it spends real money
		// on a provider the user may not have configured. This tool spends
		// nothing — it moves bytes we already hold — and it is the only way to
		// turn ANY attachment into a file, which is a file operation every
		// workflow can want. Withholding it is what forced a model to
		// regenerate an image it already had. Server-located because the bytes
		// are in the database; the file still reaches the user's disk through
		// the daemon client on the tool context.
		{ToolSaveAttachment, (*ToolsFactory).SaveAttachment, []ToolTag{TagFile, TagCodingDefault}, PlacementServer, false},
		// Neither attachment tool, nor present_image, is in coding:core: they
		// serve the turns that involve an attachment or a screenshot, and a
		// coding:core agent loads them then.
		//
		// Shows a file from the machine to the USER. Server-located because
		// the image becomes an attachment row; the bytes are read from the
		// user's disk through the daemon client, as view reads them. Read-only
		// and in plan mode: it changes nothing on the machine.
		{ToolPresentImage, (*ToolsFactory).PresentImage, []ToolTag{TagFile, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		// Turns a file from the machine into an attachment id, the one way a
		// file an agent wrote reaches a tool that takes attachment_id (Gmail's
		// send and draft tools). Server-located and read-only for the reasons
		// present_image is; in coding:default because an agent that cannot
		// see it tells the user it "can't attach files".
		{ToolAttachFile, (*ToolsFactory).AttachFile, []ToolTag{TagFile, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolWrite, (*ToolsFactory).Write, []ToolTag{TagFile, TagCodingDefault, TagCodingCore}, PlacementAny, false},
		{ToolEdit, (*ToolsFactory).Edit, []ToolTag{TagFile, TagCodingDefault, TagCodingCore}, PlacementAny, false},
		// Not TagCodingDefault: ~4KB of schema for something edit plus a shell
		// sed already cover at turn 1. Still in tag:file, and loadable via
		// load_tool; the refactor preset names it directly.
		{ToolFindReplace, (*ToolsFactory).FindAndReplace, []ToolTag{TagFile}, PlacementAny, false},

		// Search: there are no dedicated grep/glob LLM tools. Agents search with
		// the shell (ripgrep preferred, degrading to grep -r/find). The shell
		// therefore carries TagSearch so `tag:search` still resolves to a real
		// search path for existing presets and user configs.
		//
		// The scoped-search guarantees the deleted tools provided — repo-rooted,
		// node_modules/.git/dist/vendor excluded, bounded results — are NOT
		// provided by the shell. What survives is shell_search_guard.go, which
		// refuses filesystem-wide and home-wide scans before dispatch; that guard
		// is the only thing standing between an agent and a `find /`, so it must
		// stay whether or not the search tools exist.

		// Shared tasks and goals (work_tools.go), feature-gated. tag:work
		// loads them all for an entitled caller; the reads also carry
		// TagReadOnly.
		{ToolListWork, (*ToolsFactory).ListWork, []ToolTag{TagWork, TagReadOnly}, PlacementServer, false},
		{ToolGetWorkTask, (*ToolsFactory).GetWorkTask, []ToolTag{TagWork, TagReadOnly}, PlacementServer, false},
		{ToolSaveWorkTask, (*ToolsFactory).SaveWorkTask, []ToolTag{TagWork}, PlacementServer, false},
		{ToolMoveWorkTask, (*ToolsFactory).MoveWorkTask, []ToolTag{TagWork}, PlacementServer, false},
		{ToolCommentWorkTask, (*ToolsFactory).CommentWorkTask, []ToolTag{TagWork}, PlacementServer, false},
		{ToolLinkWorkTask, (*ToolsFactory).LinkWorkTask, []ToolTag{TagWork}, PlacementServer, false},
		{ToolListWorkGoals, (*ToolsFactory).ListWorkGoals, []ToolTag{TagWork, TagReadOnly}, PlacementServer, false},
		{ToolSaveWorkGoal, (*ToolsFactory).SaveWorkGoal, []ToolTag{TagWork}, PlacementServer, false},
		{ToolClaimWorkTask, (*ToolsFactory).ClaimWorkTask, []ToolTag{TagWork}, PlacementServer, false},
		{ToolFinishWorkClaim, (*ToolsFactory).FinishWorkClaim, []ToolTag{TagWork}, PlacementServer, false},

		// Execution tools - platform-specific shell tool (bash on Unix, PowerShell on Windows)
		// Use tag:shell to get the appropriate shell tool for any platform.
		// These MUST run on the daemon — they need the user's filesystem/project context.
		//
		// `tag:shell` carries the whole SHELL FAMILY, not just the shell tool. The
		// shell tool's own description tells the model: "Use 'run_in_background: true'
		// ... You can then use shell_output to check output, shell_kill to terminate, and
		// shell_list to see all running processes." Granting the shell without those
		// three therefore hands an agent instructions for tools it does not have —
		// which is exactly how a reviewer holding `tag:shell` was ordered to read a
		// dev server's port out of `shell_output`, found no such tool, and filed an
		// evidence-free `stuck`. They are also useless on their own: nothing can be
		// in `shell_list` for an agent that cannot start a process. Keeping the tag
		// whole is what stops the next prompt from drifting the same way — and
		// `!tag:shell` correspondingly removes the family, which is what an author
		// excluding the shell means.
		{ShellToolName, (*ToolsFactory).Shell, []ToolTag{TagExecution, TagShell, TagSearch, TagCodingDefault, TagCodingCore}, PlacementDaemon, false},
		{ToolShellList, (*ToolsFactory).ShellList, []ToolTag{TagExecution, TagShell, TagReadOnly, TagCodingPlan, TagCodingDefault, TagCodingCore}, PlacementDaemon, false},
		{ToolShellOutput, (*ToolsFactory).ShellOutput, []ToolTag{TagExecution, TagShell, TagReadOnly, TagCodingPlan, TagCodingDefault, TagCodingCore}, PlacementDaemon, false},
		// Preemptable: a wait is exactly the call a new message should cut
		// short, and ending it early stops nothing — the process keeps running.
		{ToolShellWait, (*ToolsFactory).ShellWait, []ToolTag{TagExecution, TagShell, TagReadOnly, TagCodingPlan, TagCodingDefault, TagCodingCore}, PlacementDaemon, true},
		// wait_for_machine is server-placed: it reads the registry and the
		// transport, not the machine. Preemptable for the same reason as
		// shell_wait — a new message should cut a wait short, and ending it
		// early changes nothing. It is preloaded into every run whose machine
		// is remote (call_llm's withWaitForMachine) rather than loaded on
		// demand: it is needed exactly when a machine tool has just failed, and
		// a model that must first discover it ends its turn instead. That
		// preload is why coding:core leaves it out.
		{ToolWaitForMachine, (*ToolsFactory).WaitForMachine, []ToolTag{TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, true},
		// The user's own machines, through the control plane as the user
		// (machine_tools.go). Loaded on demand; manage_machine's start and
		// resize need an approval card, as do its label action and every
		// manage_machine_pool change (machine_pool_tools.go).
		{ToolListMachines, (*ToolsFactory).ListMachines, []ToolTag{TagReadOnly}, PlacementServer, false},
		{ToolManageMachine, (*ToolsFactory).ManageMachine, nil, PlacementServer, false},
		{ToolManageMachinePool, (*ToolsFactory).ManageMachinePool, nil, PlacementServer, false},
		// Forge Changes (remote config, rollouts, A/B tests), through the
		// control plane's ChangesService as the user (change_tools.go).
		// Loaded on demand; manage_change's launch, roll_out and ramp up need
		// an approval card, and stop never does.
		{ToolListChanges, (*ToolsFactory).ListChanges, []ToolTag{TagReadOnly}, PlacementServer, false},
		{ToolGetChange, (*ToolsFactory).GetChange, []ToolTag{TagReadOnly}, PlacementServer, false},
		{ToolManageChange, (*ToolsFactory).ManageChange, nil, PlacementServer, false},
		{ToolChangeResults, (*ToolsFactory).ChangeResults, []ToolTag{TagReadOnly}, PlacementServer, false},
		// stop_change_arm only stops, and only a change opted in to Autopilot
		// stopping it (change_arm_stop.go): autopilot-oncall's arm_stop node.
		{ToolStopChangeArm, (*ToolsFactory).StopChangeArm, nil, PlacementServer, false},
		// An environment's status page notices, listed and drafted through the
		// control plane's StatusService as the user (status_notice_tools.go).
		// Loaded on demand; it publishes nothing.
		{ToolManageStatusNotice, (*ToolsFactory).ManageStatusNotice, nil, PlacementServer, false},
		// The hosted secrets the user may use, by name, never by value,
		// through the control plane's ListUsableSecrets as the user
		// (list_secrets.go). Loaded on demand; orchestrator tier; offered
		// only where there is a control plane (NeedsControlPlane).
		{ToolListSecrets, (*ToolsFactory).ListSecrets, []ToolTag{TagReadOnly}, PlacementServer, false},
		// GTM: an org's go-to-market workspace through internal/gtm, as an
		// agent for the chat's user (gtm_tools.go). Every one is
		// feature-gated (feature_gated.go): to a caller not entitled to GTM
		// it does not exist. Server-placed, so they work in no-machine runs.
		// Each carries TagGTM (tag:gtm loads them all, for an entitled caller
		// only); the reads also carry TagReadOnly. send_gtm_email needs the
		// owner's card for every send and is withheld unattended
		// (unattended.go).
		{ToolListGtmStrategies, (*ToolsFactory).ListGtmStrategies, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmStrategy, (*ToolsFactory).SaveGtmStrategy, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmStrategyLibrary, (*ToolsFactory).ListGtmStrategyLibrary, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolListGtmCampaigns, (*ToolsFactory).ListGtmCampaigns, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmCampaign, (*ToolsFactory).SaveGtmCampaign, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmCalendar, (*ToolsFactory).ListGtmCalendar, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmItem, (*ToolsFactory).SaveGtmItem, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmChannels, (*ToolsFactory).ListGtmChannels, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmChannel, (*ToolsFactory).SaveGtmChannel, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolGetGtmPositioning, (*ToolsFactory).GetGtmPositioning, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolCheckGtmClaims, (*ToolsFactory).CheckGtmClaims, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmPositioning, (*ToolsFactory).SaveGtmPositioning, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmFacts, (*ToolsFactory).ListGtmFacts, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmFact, (*ToolsFactory).SaveGtmFact, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolSaveGtmFirstPartySources, (*ToolsFactory).SaveGtmFirstPartySources, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmMetrics, (*ToolsFactory).ListGtmMetrics, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmMetric, (*ToolsFactory).SaveGtmMetric, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolReadProductAnalytics, (*ToolsFactory).ReadProductAnalytics, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolAttachGtmAsset, (*ToolsFactory).AttachGtmAsset, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolSendGtmEmail, (*ToolsFactory).SendGtmEmail, []ToolTag{TagGTM}, PlacementServer, false},
		// Linked workflows (gtm_workflow_tools.go): a link enables nothing.
		{ToolLinkGtmWorkflow, (*ToolsFactory).LinkGtmWorkflow, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolGetGtmWorkflowTemplate, (*ToolsFactory).GetGtmWorkflowTemplate, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		// A campaign's steps (gtm_outreach_tools.go): read, and DOING / DONE.
		{ToolListGtmCampaignSteps, (*ToolsFactory).ListGtmCampaignSteps, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolUpdateGtmCampaignStep, (*ToolsFactory).UpdateGtmCampaignStep, []ToolTag{TagGTM}, PlacementServer, false},
		// Prospects (gtm_outreach_tools.go): record, read, and set a
		// contact RESEARCHED / NOT_A_FIT in a campaign.
		{ToolSaveGtmProspect, (*ToolsFactory).SaveGtmProspect, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmProspects, (*ToolsFactory).ListGtmProspects, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSetGtmProspectStatus, (*ToolsFactory).SetGtmProspectStatus, []ToolTag{TagGTM}, PlacementServer, false},
		// The briefs every draft starts from, and the org's angles
		// (gtm_voice_tools.go).
		{ToolGetGtmDraftingBrief, (*ToolsFactory).GetGtmDraftingBrief, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolGetGtmCampaignBrief, (*ToolsFactory).GetGtmCampaignBrief, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolListGtmAngles, (*ToolsFactory).ListGtmAngles, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmAngle, (*ToolsFactory).SaveGtmAngle, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolGetGtmThread, (*ToolsFactory).GetGtmThread, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		// The CRM sync (gtm_crm_tools.go): the outbox rendered to CRM calls,
		// and its acknowledgement.
		{ToolListGtmCrmOutbox, (*ToolsFactory).ListGtmCrmOutbox, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolAckGtmCrmSync, (*ToolsFactory).AckGtmCrmSync, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolPlanGtmCrmSetup, (*ToolsFactory).PlanGtmCrmSetup, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolResolveGtmCrmStage, (*ToolsFactory).ResolveGtmCrmStage, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolRecordGtmReply, (*ToolsFactory).RecordGtmReply, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolRecordGtmPublishPR, (*ToolsFactory).RecordGtmPublishPR, []ToolTag{TagGTM}, PlacementServer, false},
		// A DRAFT share link for a person to activate (gtm_share_tools.go).
		{ToolCreateGtmShareLink, (*ToolsFactory).CreateGtmShareLink, []ToolTag{TagGTM}, PlacementServer, false},
		// Signals (gtm_signal_tools.go): an agent saves signals and PAUSED
		// monitors; turning a monitor on, replying and dismissing are a
		// person's.
		{ToolListGtmSignalMonitors, (*ToolsFactory).ListGtmSignalMonitors, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolFilterNewGtmSignals, (*ToolsFactory).FilterNewGtmSignals, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmSignals, (*ToolsFactory).SaveGtmSignals, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmSignals, (*ToolsFactory).ListGtmSignals, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmSignalMonitor, (*ToolsFactory).SaveGtmSignalMonitor, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolMarkGtmSignalsDigested, (*ToolsFactory).MarkGtmSignalsDigested, []ToolTag{TagGTM}, PlacementServer, false},
		// The work ledger and prospect keys (gtm_work_tools.go): a run
		// claims and closes its subjects; unblocking is a person's.
		{ToolClaimGtmWork, (*ToolsFactory).ClaimGtmWork, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolFinishGtmWork, (*ToolsFactory).FinishGtmWork, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolFilterNewGtmProspects, (*ToolsFactory).FilterNewGtmProspects, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		// Events (gtm_event_tools.go): an agent records SUGGESTED events and
		// people met; every status past that is a person's.
		{ToolListGtmEvents, (*ToolsFactory).ListGtmEvents, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmEvent, (*ToolsFactory).SaveGtmEvent, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolLinkGtmEventContact, (*ToolsFactory).LinkGtmEventContact, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolGetGtmEventFinderConfig, (*ToolsFactory).GetGtmEventFinderConfig, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSaveGtmEvents, (*ToolsFactory).SaveGtmEvents, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolRunGtmBlogPublisher, (*ToolsFactory).RunGtmBlogPublisher, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolSaveGtmAdDraft, (*ToolsFactory).SaveGtmAdDraft, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolListGtmAds, (*ToolsFactory).ListGtmAds, []ToolTag{TagGTM, TagReadOnly}, PlacementServer, false},
		{ToolSyncGtmAdResults, (*ToolsFactory).SyncGtmAdResults, []ToolTag{TagGTM}, PlacementServer, false},
		{ToolParseGtmEventFeed, (*ToolsFactory).ParseGtmEventFeed, []ToolTag{TagGTM}, PlacementServer, false},
		// Asks a person, on an approval card, to connect an integration in
		// the connection dialog (connection_proposal_tool.go). Loaded on
		// demand; the agent never sees the credential.
		{ToolProposeConnection, (*ToolsFactory).ProposeConnection, nil, PlacementServer, false},
		{ToolRequestCredential, (*ToolsFactory).RequestCredential, nil, PlacementServer, false},
		// One command with stored secrets in its environment, after the
		// person approves that exact use on its card (run_with_secrets.go).
		// Loaded on demand; orchestrator tier; refused unattended.
		{ToolRunWithSecrets, (*ToolsFactory).RunWithSecrets, nil, PlacementServer, false},
		{ToolShellKill, (*ToolsFactory).ShellKill, []ToolTag{TagExecution, TagShell, TagCodingDefault, TagCodingCore}, PlacementDaemon, false},

		// prove_test reverts the fix, runs a test expecting failure, restores,
		// and runs it again expecting success. Daemon-located because the
		// snapshot, swap and restore must happen in the process on the machine
		// that holds the files: a restore that crossed the network could be
		// lost with the connection, leaving the user's fix replaced by the old
		// code.
		//
		// Deliberately NOT TagCodingDefault. For the length of one test run it
		// puts OLD code on disk in a working tree other agents may be building
		// in, so an agent should reach for it on purpose. The presets whose job
		// is writing a fix and its test (implementer, forge_implementer,
		// tester) name it directly; everyone else can load it.
		{ToolProveTest, (*ToolsFactory).ProveTest, []ToolTag{TagExecution, TagFile}, PlacementDaemon, false},

		// Network tools. In coding:default, not coding:core (~7KB together):
		// a coding:core agent loads them when it needs the web, and a preset
		// whose job is research names tag:web. Both are pure net/http plus HTML parsing — no filesystem,
		// no subprocess — so they carry no daemon requirement. They were daemon-routed
		// so outbound requests would originate from the user's machine; that is now
		// paid for elsewhere, because RequiresDaemon treats a daemon-located tool in a
		// node's filter as proof the whole workflow needs a daemon. With TagCodingDefault on
		// both, `tag:coding:default` alone was enough to fire the preflight gate and refuse a
		// workflow that never touches the user's machine.
		{ToolFetch, (*ToolsFactory).Fetch, []ToolTag{TagWeb, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementPreferDaemon, false},
		{ToolWebSearch, (*ToolsFactory).WebSearch, []ToolTag{TagWeb, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementAny, false},

		// Media tools. Deliberately NOT TagCodingDefault: generating an image costs
		// real money on a provider the user may not have configured, and it is
		// irrelevant to the coding workflows that make up most of the product.
		// Opt in with `tag:media` or by naming generate_image in tool_filter.
		//
		// Server-located because it needs the database and an outbound API
		// call, neither of which the daemon has. save_to still reaches the
		// user's disk — through the daemon client on the tool context, the
		// same way every other server-run tool does.
		{ToolGenerateImage, (*ToolsFactory).GenerateImage, []ToolTag{TagMedia}, PlacementServer, false},
		// Server-located for the same reason, plus it holds a render open for
		// minutes and must write its job record before polling.
		{ToolGenerateVideo, (*ToolsFactory).GenerateVideo, []ToolTag{TagMedia}, PlacementServer, false},

		// Planning tools. In coding:default, not coding:core: most turns of
		// most agents never plan, and the four together are ~12KB of schema.
		// A coding:core agent loads them when it plans (load_tool lists them).
		{ToolCreatePlan, (*ToolsFactory).CreatePlan, []ToolTag{TagPlanning, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolUpdatePlan, (*ToolsFactory).UpdatePlan, []ToolTag{TagPlanning, TagCodingPlan}, PlacementServer, false},
		{ToolGetPlan, (*ToolsFactory).GetPlan, []ToolTag{TagPlanning, TagReadOnly, TagCodingPlan}, PlacementServer, false},

		// Task tools
		{ToolListTasks, (*ToolsFactory).ListTasks, []ToolTag{TagPlanning, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolAddTask, (*ToolsFactory).AddTask, []ToolTag{TagPlanning, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolUpdateTask, (*ToolsFactory).UpdateTask, []ToolTag{TagPlanning, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolCreateSubtask, (*ToolsFactory).CreateSubtask, []ToolTag{TagPlanning, TagCodingPlan}, PlacementServer, false},
		{ToolAddDependency, (*ToolsFactory).AddDependency, []ToolTag{TagPlanning, TagCodingPlan}, PlacementServer, false},
		{ToolRemoveDependency, (*ToolsFactory).RemoveDependency, []ToolTag{TagPlanning, TagCodingPlan}, PlacementServer, false},
		{ToolListReadyTasks, (*ToolsFactory).ListReadyTasks, []ToolTag{TagPlanning, TagReadOnly, TagCodingPlan}, PlacementServer, false},

		// Spawn observability/messaging/control tools. An agent that already
		// holds a handle to a sub-agent it spawned needs no extra privilege to
		// look at it, talk to it, or stop it, so these are NOT gated at
		// orchestrator tier — see MinimumPermissionForTool.
		//
		// spawn_status is preemptable for the same reason shell_wait is: with
		// wait: true it can block for twenty minutes, and an orchestrator parked
		// on one sub-agent must still hear the user, its parent, or the OTHER
		// sub-agents finishing. Without wait it answers in milliseconds, so
		// there is nothing to cut short.
		{ToolSpawnStatus, (*ToolsFactory).SpawnStatus, []ToolTag{TagReadOnly}, PlacementServer, true},
		{ToolSpawnSend, (*ToolsFactory).SpawnSend, []ToolTag{}, PlacementServer, false},
		{ToolSpawnStop, (*ToolsFactory).SpawnStop, []ToolTag{}, PlacementServer, false},

		// Run-management tools. These act on detached, top-level runs (chats)
		// the calling chat's user owns, not on the caller's own sub-agents —
		// that is spawn_*. They are in no curated bundle: a workflow grants
		// them by naming tag:runs or the tool, and the orchestrator-tier ones
		// are further gated in MinimumPermissionForTool.
		{ToolStartRun, (*ToolsFactory).StartRun, []ToolTag{TagRuns}, PlacementServer, false},
		{ToolListRuns, (*ToolsFactory).ListRuns, []ToolTag{TagRuns, TagReadOnly}, PlacementServer, false},
		{ToolListInbox, (*ToolsFactory).ListInbox, []ToolTag{TagRuns, TagReadOnly}, PlacementServer, false},
		{ToolGetRun, (*ToolsFactory).GetRun, []ToolTag{TagRuns, TagReadOnly}, PlacementServer, false},
		{ToolControlRun, (*ToolsFactory).ControlRun, []ToolTag{TagRuns}, PlacementServer, false},
		{ToolSendToRun, (*ToolsFactory).SendToRun, []ToolTag{TagRuns}, PlacementServer, false},

		// Analysis tools - conditionally add project analyzer
		{ToolSourcegraph, (*ToolsFactory).Sourcegraph, []ToolTag{TagAnalysis, TagReadOnly, TagCodingPlan}, PlacementAny, false},

		// code_context is a SYMBOL-graph tool, not a text-search tool, which is
		// why it exists where the grep/glob tools above were deleted. It answers
		// "who calls this / what implements this" — questions ripgrep cannot
		// compute at all, because a call site never names its receiver's type.
		// It is TagCodingDefault because its value is in replacing a multi-turn grep
		// walk, and a tool an agent must first discover does not get used.
		// Daemon-located: it needs the real checkout and a language server.
		{ToolCodeContext, (*ToolsFactory).CodeContext, []ToolTag{TagAnalysis, TagSearch, TagReadOnly, TagCodingPlan, TagCodingDefault, TagCodingCore}, PlacementDaemon, false},

		// State tools
		// Note: StateTransition is registered dynamically with flow context

		// Metadata tools
		{ToolMetadataWriter, (*ToolsFactory).MetadataWriter, []ToolTag{}, PlacementDaemon, false},

		// Defect reporting. In the coding bundles because an agent reaches for
		// it at the moment something breaks — a tool it must first discover is
		// one it does not use. Not in coding:core: an agent that may load it
		// but was not handed it gets call_llm's report_bug note, one sentence
		// naming it, instead of its schema in every turn. Server-placed: it
		// needs no filesystem, and the worker is where the Sentry DSN is.
		{ToolReportBug, (*ToolsFactory).ReportBug, []ToolTag{TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},

		// Inbox notices. In no bundle: a workflow names it (an invoke_tool
		// node, or an agent's tools: list). Server-placed: it writes one row
		// for the run's owner.
		{ToolNotify, (*ToolsFactory).Notify, []ToolTag{}, PlacementServer, false},

		// Memory (memory_tools.go): Reliant's scoped memory store, as an
		// agent for the chat's owner. Server-placed, so they work in
		// no-machine runs, and not feature-gated: memory is on for everyone.
		// recall and remember are in the coding bundle (an agent that must
		// first discover memory does not use it); revise_memory is loaded
		// when a recalled fact needs it. A thread that excludes ambient
		// memory is handed none of them (Capabilities.ExcludeAmbientMemory).
		{ToolRecall, (*ToolsFactory).Recall, []ToolTag{TagMemory, TagReadOnly, TagCodingPlan, TagCodingDefault}, PlacementServer, false},
		{ToolRemember, (*ToolsFactory).Remember, []ToolTag{TagMemory, TagCodingDefault}, PlacementServer, false},
		{ToolReviseMemory, (*ToolsFactory).ReviseMemory, []ToolTag{TagMemory}, PlacementServer, false},

		// Component tools
		{ToolComponentLibrary, (*ToolsFactory).ComponentLibrary, []ToolTag{TagReadOnly, TagCodingPlan}, PlacementAny, false},

		// Worktree tools
		{ToolWorktree, (*ToolsFactory).Worktree, []ToolTag{}, PlacementAny, false},

		// Skill tools
		{ToolSkill, (*ToolsFactory).Skill, []ToolTag{TagCodingDefault, TagCodingCore, TagReadOnly, TagCodingPlan}, PlacementAny, false},

		// Load tool (dynamic tool loading)
		{ToolLoadTool, (*ToolsFactory).LoadTool, []ToolTag{TagCodingDefault, TagCodingCore, TagReadOnly, TagCodingPlan}, PlacementAny, false},

		// Code manipulation tools
		{ToolMoveCode, (*ToolsFactory).MoveCode, []ToolTag{TagFile}, PlacementAny, false},

		// Workflow editing tools
		{ToolCreateWorkflow, (*ToolsFactory).CreateWorkflow, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolEditWorkflow, (*ToolsFactory).EditWorkflow, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolWriteWorkflow, (*ToolsFactory).WriteWorkflow, []ToolTag{TagWorkflow}, PlacementServer, false},
		// A workflow declares when it runs; this shows what the user has
		// enabled. Beside the editing tools because an agent that wrote a
		// triggers: block reaches for it next.
		{ToolListTriggers, (*ToolsFactory).ListTriggers, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolFireTrigger, (*ToolsFactory).FireTrigger, []ToolTag{TagWorkflow, TagRuns}, PlacementServer, false},
		{ToolCreateTriggerActivation, (*ToolsFactory).CreateTriggerActivation, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolUpdateTriggerActivation, (*ToolsFactory).UpdateTriggerActivation, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolEnableTrigger, (*ToolsFactory).EnableTrigger, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolPauseTrigger, (*ToolsFactory).PauseTrigger, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolDeleteTrigger, (*ToolsFactory).DeleteTrigger, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolListTriggerEvents, (*ToolsFactory).ListTriggerEvents, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		// Proposes an automation; the user reviews it in the app and presses
		// Create. Pure validation, so it runs anywhere.
		{ToolDraftAutomation, (*ToolsFactory).DraftAutomation, []ToolTag{TagWorkflow, TagReadOnly}, PlacementAny, false},

		// Workflow discovery tools
		{ToolGetSchema, (*ToolsFactory).GetSchema, []ToolTag{TagWorkflow, TagReadOnly}, PlacementAny, false},
		{ToolGetCELReference, (*ToolsFactory).GetCELReference, []ToolTag{TagWorkflow, TagReadOnly}, PlacementAny, false},
		{ToolCELEval, (*ToolsFactory).CELEval, []ToolTag{TagWorkflow, TagReadOnly}, PlacementAny, false},
		{ToolListWorkflows, (*ToolsFactory).ListWorkflows, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolGetWorkflow, (*ToolsFactory).GetWorkflow, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolGetWorkflowSuggestions, (*ToolsFactory).GetWorkflowSuggestions, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolListPresets, (*ToolsFactory).ListPresets, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolGetPreset, (*ToolsFactory).GetPreset, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		// Integration discovery: find an action ref, then read its schema,
		// before writing a `type: action` node. Server-placed because
		// "connected" reads the caller's connections from the database.
		{ToolSearchIntegrations, (*ToolsFactory).SearchIntegrations, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolGetIntegrationSchema, (*ToolsFactory).GetIntegrationSchema, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},

		// Interaction tools
		// ask_user is a schema-only tool — execution is intercepted by the workflow
		// runtime (splitProtoToolCalls → executeAskUserInline), not the normal tool path.
		// Preloaded for the coding agent (and its plan mode): asking is async by
		// default, so an agent that can ask without stopping should never have to
		// load_tool first to do it. Its companions follow it in (below).
		{ToolAskUser, (*ToolsFactory).AskUser, []ToolTag{TagCodingDefault, TagCodingCore, TagCodingPlan}, PlacementServer, false},
		// ask_user's companions: what you (and your sub-agents) still wait
		// on, and retracting an async question its default made moot. No
		// tags: they are handed to any agent that can ask, or that has
		// sub-agents that might (capabilities.go, structural tools).
		{ToolListPendingQuestions, (*ToolsFactory).ListPendingQuestions, []ToolTag{TagReadOnly}, PlacementServer, false},
		{ToolWithdrawQuestion, (*ToolsFactory).WithdrawQuestion, nil, PlacementServer, false},
		// wait_for parks the chat on a condition outside it and resumes it
		// with the result (wait_tools.go). Preloaded for the coding agent
		// (owner, 2026-12-16): its point is to stop polling, and a model
		// that must first discover a tool keeps polling instead. It is
		// feature-gated (featuregate.Wait), so the tag reaches it only for
		// an entitled caller. list_waits and cancel_wait have no bundle
		// tag: they are handed to whoever is offered wait_for
		// (capabilities.go, structural tools).
		{ToolWaitFor, (*ToolsFactory).WaitFor, []ToolTag{TagCodingDefault, TagCodingCore}, PlacementServer, false},
		{ToolListWaits, (*ToolsFactory).ListWaits, []ToolTag{TagReadOnly}, PlacementServer, false},
		{ToolCancelWait, (*ToolsFactory).CancelWait, nil, PlacementServer, false},
		// request_machine has no tags: a run with no machine is handed it
		// directly (handlers/no_machine.go), and the capability resolver
		// excludes it from every other run however a filter names it. See
		// OnlyWithoutMachine.
		{ToolRequestMachine, (*ToolsFactory).RequestMachine, nil, PlacementServer, false},

		// Scenario tools
		{ToolListScenarios, (*ToolsFactory).ListScenarios, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolViewScenario, (*ToolsFactory).ViewScenario, []ToolTag{TagWorkflow, TagReadOnly}, PlacementServer, false},
		{ToolEditScenario, (*ToolsFactory).EditScenario, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolWriteScenario, (*ToolsFactory).WriteScenario, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolDeleteScenario, (*ToolsFactory).DeleteScenario, []ToolTag{TagWorkflow}, PlacementServer, false},
		{ToolRunScenario, (*ToolsFactory).RunScenario, []ToolTag{TagWorkflow}, PlacementServer, false},
	}

	return append(tools, projectAnalyzerDefinition())
}

// projectAnalyzerDefinition is split out so tests can inspect its placement. It walks the
// checkout on disk, so it must run on the daemon.
func projectAnalyzerDefinition() ToolDefinition {
	return ToolDefinition{
		Name:      ToolProjectAnalyzer,
		Factory:   (*ToolsFactory).ProjectAnalyzer,
		Tags:      []ToolTag{TagAnalysis, TagReadOnly, TagCodingPlan},
		Placement: PlacementDaemon,
	}
}
