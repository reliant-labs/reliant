// Copyright (c) 2025 Reliant Labs
package tools

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// LoadToolParams defines the parameters for the load_tool tool.
type LoadToolParams struct {
	Name  string `json:"name,omitempty" jsonschema:"description=Tool name to load (exact name from the available tools list)"`
	Query string `json:"query,omitempty" jsonschema:"description=Search for tools by keyword"`
}

// LoadToolMetadata is what load_tool returns to the runtime: the tools it
// granted. execute_tools records it on the call's result row
// (tool_call_results.granted_tools) and unions it across the batch into
// ExecuteToolsOutput.granted_tools; the workflow records that per thread, and
// the thread's next call_llm offers them. A run restarted from its checkpoint
// rebuilds the per-thread record from the result rows.
type LoadToolMetadata struct {
	LoadedTools []string `json:"loaded_tools,omitempty"`
}

type loadToolTool struct {
	deferredTools []string
}

const loadToolDescription = `Load a tool that isn't loaded yet, or search for one. Loaded tools are available on your next turn.
- {"name": "sourcegraph"}: one tool by exact name
- {"name": "tag:workflow"}: every tool carrying a tag (each still checked against what this agent may load)
- {"query": "workflow"}: search tool names and tags by keyword`

// deferredFamilyMin is the size from which load_tool's description collapses
// a family of deferred tools (github__*, mcp__<server>__*, tag:gtm) to its
// count and a few examples. Listing every name cost ~4 KB of every request,
// mostly integration and MCP families an agent finds with one query anyway.
const deferredFamilyMin = 4

// deferredFamilyExamples is how many of a collapsed family's names are shown.
const deferredFamilyExamples = 3

// collapsedTags are the tags whose deferred tools the description summarizes
// as one family, loadable whole with tag:<tag>.
var collapsedTags = []ToolTag{TagGTM, TagWork}

func NewLoadToolTool() Tool {
	return NewToolWrapper[LoadToolParams, ToolResponse](&loadToolTool{})
}

func (t *loadToolTool) Name() string {
	return ToolLoadTool
}

// Description advertises the deferred tools: a family of related tools as its
// count and first few names, every other tool by name. The deferred list is
// sorted (Capabilities.Deferred), so the text is stable turn to turn and the
// prompt cache holds.
func (t *loadToolTool) Description() string {
	if len(t.deferredTools) == 0 {
		return loadToolDescription
	}
	families, plain := groupDeferredTools(t.deferredTools)

	var sb strings.Builder
	sb.WriteString(loadToolDescription)
	fmt.Fprintf(&sb, "\n\nNot loaded yet (%d):\n", len(t.deferredTools))
	for _, f := range families {
		examples := f.names
		if len(examples) > deferredFamilyExamples {
			examples = examples[:deferredFamilyExamples]
		}
		fmt.Fprintf(&sb, "- %s (%d): %s, …\n", f.key, len(f.names), strings.Join(examples, ", "))
	}
	if len(plain) > 0 {
		fmt.Fprintf(&sb, "- %s\n", strings.Join(plain, ", "))
	}
	sb.WriteString(`List a family with load_tool(query="<prefix or tag>"); load a whole tag with load_tool(name="tag:<tag>").`)
	return sb.String()
}

// deferredFamily is a group of deferred tools load_tool's description shows
// as one line.
type deferredFamily struct {
	key   string
	names []string
}

// groupDeferredTools splits names into families of at least deferredFamilyMin
// (sorted by key, names in input order) and the rest. A tool's family is a
// collapsed tag it carries, else its MCP server (mcp__<server>__*), else its
// namespace prefix (github__*).
func groupDeferredTools(names []string) ([]deferredFamily, []string) {
	index := registryIndex()
	byKey := map[string][]string{}
	var keys []string
	keyOf := make([]string, len(names))
	for i, name := range names {
		key := deferredFamilyKey(index, name)
		keyOf[i] = key
		if key == "" {
			continue
		}
		if _, seen := byKey[key]; !seen {
			keys = append(keys, key)
		}
		byKey[key] = append(byKey[key], name)
	}
	sort.Strings(keys)

	var families []deferredFamily
	for _, key := range keys {
		if len(byKey[key]) >= deferredFamilyMin {
			families = append(families, deferredFamily{key: key, names: byKey[key]})
		}
	}
	var plain []string
	for i, name := range names {
		if keyOf[i] == "" || len(byKey[keyOf[i]]) < deferredFamilyMin {
			plain = append(plain, name)
		}
	}
	return families, plain
}

func deferredFamilyKey(index map[string]ToolDefinition, name string) string {
	if def, ok := index[name]; ok {
		for _, tag := range collapsedTags {
			if slices.Contains(def.Tags, tag) {
				return "tag:" + string(tag)
			}
		}
	}
	if rest, ok := strings.CutPrefix(name, MCPToolPrefix); ok {
		if server, _, found := strings.Cut(rest, "__"); found {
			return MCPToolPrefix + server + "__*"
		}
		return ""
	}
	if prefix, _, found := strings.Cut(name, "__"); found && prefix != "" {
		return prefix + "__*"
	}
	return ""
}

func (t *loadToolTool) RequiresPermission(params LoadToolParams) (bool, error) {
	return false, nil
}

func (t *loadToolTool) Execute(rctx *rctx.ToolContext, params LoadToolParams) (ToolResponse, error) {
	if params.Name == "" && params.Query == "" {
		return NewTextErrorResponse("Either 'name' or 'query' is required"), nil
	}

	caps := capabilitiesFor(rctx)

	if params.Query != "" {
		return t.searchTools(rctx, caps, params.Query), nil
	}
	if tag, ok := strings.CutPrefix(params.Name, "tag:"); ok {
		return t.loadTag(rctx, caps, tag), nil
	}
	return t.loadTool(rctx, caps, params.Name), nil
}

// capabilitiesFor is the turn's capability set, handed over by execute_tools
// on the context. A batch whose call_llm recorded none (a run that predates
// the set) gets the legacy policy, bounded by the chat row's machine fact,
// which execute_tools marks on the same context.
func capabilitiesFor(rctx *rctx.ToolContext) *Capabilities {
	if caps := CapabilitiesFrom(rctx.Context); caps != nil {
		return caps
	}
	return LegacyCapabilities(nomachine.Is(rctx.Context))
}

// loadTag loads every registry tool carrying tag. Each tool goes through
// loadTool, so loadable_tools and the permission ladder apply per tool. A
// feature-gated tool the run's owner is not entitled to is dropped before the
// list is built, so it is neither loaded nor named among the refusals: to
// this caller it does not exist. So is a deprecated tool (DeprecatedTool): a
// tag is a group, and no group reaches one; load_tool(name=...) still loads
// it where the declaration names it.
func (t *loadToolTool) loadTag(rctx *rctx.ToolContext, caps *Capabilities, tag string) ToolResponse {
	// A tag whose every tool is hidden from this caller (tag:gtm, not
	// entitled) is unknown to it, and absent from the tags it is told of.
	if _, known := TagDescriptions[ToolTag(tag)]; !known || caps.HidesTag(ToolTag(tag)) {
		return NewTextErrorResponse(fmt.Sprintf("Unknown tag '%s'. Known tags: %s.", tag, strings.Join(caps.KnownTags(), ", ")))
	}

	var loaded, already, refused, names []string
	for _, def := range GetToolRegistry() {
		if caps.notEntitled(def.Name) || DeprecatedTool(def.Name) != "" {
			continue
		}
		for _, dt := range def.Tags {
			if string(dt) == tag {
				names = append(names, def.Name)
				break
			}
		}
	}
	sort.Strings(names)

	if len(names) == 0 {
		msg := fmt.Sprintf("Tag '%s' is known but no built-in tools carry it, so nothing was loaded.", tag)
		if ToolTag(tag) == TagMCP {
			msg += " MCP tools load individually by their `mcp__...` name, e.g. load_tool(name=\"mcp__server__tool\")."
		}
		return NewTextResponse(msg)
	}

	for _, name := range names {
		if caps.Offers(name) {
			already = append(already, name)
			continue
		}
		resp := t.loadTool(rctx, caps, name)
		if resp.IsError {
			refused = append(refused, fmt.Sprintf("%s (%s)", name, resp.Content))
			continue
		}
		loaded = append(loaded, name)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Tag '%s': %d loaded, %d already loaded, %d refused.\n", tag, len(loaded), len(already), len(refused))
	if len(loaded) > 0 {
		fmt.Fprintf(&sb, "\nLoaded (available on your next turn): %s\n", strings.Join(loaded, ", "))
	}
	if len(already) > 0 {
		fmt.Fprintf(&sb, "\nAlready loaded: %s\n", strings.Join(already, ", "))
	}
	for i, r := range refused {
		if i == 0 {
			sb.WriteString("\nRefused:\n")
		}
		fmt.Fprintf(&sb, "- %s\n", r)
	}
	response := NewTextResponse(sb.String())
	if len(loaded) > 0 {
		return WithResponseMetadata(response, LoadToolMetadata{LoadedTools: loaded})
	}
	return response
}

// loadTool grants one tool. The decision is the turn's capability set — the
// same set the menu was built from and execution enforces — so a tool this
// grants is one the next call_llm will offer.
func (t *loadToolTool) loadTool(rctx *rctx.ToolContext, caps *Capabilities, name string) ToolResponse {
	if caps.Offers(name) {
		return NewTextResponse(fmt.Sprintf("Tool '%s' is already loaded.", name))
	}
	if refusal := caps.LoadRefusal(name); refusal != "" {
		return NewTextErrorResponse(refusal)
	}

	// A media tool the user has no provider for would load fine and then fail
	// at call time. Refuse here, with the fix, instead.
	if message, _ := mediaToolUnavailable(rctx.Context, name); message != "" {
		return NewTextErrorResponse(fmt.Sprintf("Tool '%s' was not loaded. %s.", name, message))
	}

	label := "Tool"
	if strings.HasPrefix(name, MCPToolPrefix) {
		label = "MCP tool"
	}
	response := NewTextResponse(fmt.Sprintf(
		"%s '%s' has been loaded. It will be available on your next turn.", label, name))
	return WithResponseMetadata(response, LoadToolMetadata{LoadedTools: []string{name}})
}

func (t *loadToolTool) searchTools(rctx *rctx.ToolContext, caps *Capabilities, query string) ToolResponse {
	results := SearchTools(query, caps)

	if len(results) == 0 {
		return NewTextResponse(fmt.Sprintf("No tools found matching '%s'.", query))
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d tools matching '%s':\n\n", len(results), query)

	for _, r := range results {
		tags := make([]string, len(r.Tags))
		for i, tag := range r.Tags {
			tags[i] = string(tag)
		}
		status := "available"
		switch {
		case caps.Offers(r.Name):
			status = "already loaded"
		case !r.PermissionAllowed:
			status = fmt.Sprintf("requires %s permission", r.MinPermission)
		}
		// Still listed when unusable, so the agent can tell the user why.
		if message, modality := mediaToolUnavailable(rctx.Context, r.Name); message != "" {
			status = fmt.Sprintf("unavailable: no %s-capable provider configured. %s", modality, message)
			// Not a matter of providers: said as it is.
			if message == models.NewMediaRunScopeError(modality).Message {
				status = "unavailable: " + message
			}
		}
		fmt.Fprintf(&sb, "- **%s** [%s] (%s)\n", r.Name, strings.Join(tags, ", "), status)
	}

	// The list is names only, and "task" names both the shared board and the
	// private checklist.
	if slices.ContainsFunc(results, func(r ToolSearchResult) bool { return slices.Contains(r.Tags, TagWork) }) {
		sb.WriteString("\nThe work tools are the organization's shared tasks and goals (T-123), which its members see; add_task and list_tasks are this chat's private checklist. Load all of them with load_tool(name=\"tag:work\").")
	}
	sb.WriteString("\nUse load_tool with name to load a specific tool.")
	return NewTextResponse(sb.String())
}

// searchAlias is the words a person says for a tag's tools that their names and
// tag do not carry.
type searchAlias struct {
	// own are the words for what these tools are: a match ranks like a name
	// match, so the tag's tools are listed together, in registry order.
	own []string
	// borrowed are words that usually mean something else (a GitHub issue): a
	// match on one ranks after every name match.
	borrowed []string
}

var searchAliases = map[ToolTag]searchAlias{
	TagWork: {
		own:      []string{"task", "tasks", "board", "backlog", "goal", "goals"},
		borrowed: []string{"ticket", "tickets", "issue", "issues"},
	},
}

// aliasMatch reports whether every word of q is an alias of one of def's tags,
// and whether any of them is a borrowed one. Every word, so "github issue"
// does not turn up tools that are not GitHub's.
func aliasMatch(def ToolDefinition, q string) (matched, borrowed bool) {
	words := strings.Fields(q)
	if len(words) == 0 {
		return false, false
	}
	for _, tag := range def.Tags {
		alias, ok := searchAliases[tag]
		if !ok {
			continue
		}
		matched, borrowed = true, false
		for _, w := range words {
			switch {
			case slices.Contains(alias.own, w):
			case slices.Contains(alias.borrowed, w):
				borrowed = true
			default:
				matched = false
			}
		}
		if matched {
			return true, borrowed
		}
	}
	return false, false
}

// SearchTools searches the built-in registry and the turn's connected MCP
// tools by keyword. Registry tools match on name, tag or alias
// (searchAliases); MCP tools on name, which carries the server name
// (mcp__chrome-devtools__take_screenshot) — their descriptions are not part of
// the capability set, which carries names only. Tools found only by a borrowed
// alias come last.
//
// Discovery must agree with enforcement (Capabilities.Searchable): a tool the
// set could never grant — outside loadable_tools, needing a machine on a
// no-machine run, an integration the owner has not connected, request_machine
// anywhere, a feature-gated tool the owner is not entitled to, a deprecated
// tool the declaration does not name — is left out,
// because advertising what loading will refuse teaches the model to retry
// something that cannot work. A tool above the tier stays
// listed with that status, so the agent can tell the user why it cannot have it.
func SearchTools(query string, caps *Capabilities) []ToolSearchResult {
	q := strings.ToLower(query)

	var results []ToolSearchResult
	last := map[string]bool{}
	for _, def := range GetToolRegistry() {
		matched := strings.Contains(strings.ToLower(def.Name), q)
		for _, tag := range def.Tags {
			if strings.Contains(strings.ToLower(string(tag)), q) {
				matched = true
			}
		}
		aliased, borrowed := aliasMatch(def, q)
		if (!matched && !aliased) || !caps.Searchable(def.Name) {
			continue
		}
		last[def.Name] = !matched && borrowed
		minPerm := MinimumPermissionForTool(def.Name)
		results = append(results, ToolSearchResult{
			Name:              def.Name,
			Tags:              def.Tags,
			MinPermission:     minPerm,
			PermissionAllowed: PermissionAtLeast(caps.Permission, minPerm),
		})
	}

	// MCP tools are gated by MCP configuration rather than the permission
	// ladder, so they always report as allowed once connected.
	for _, name := range caps.MCPTools {
		if !strings.Contains(strings.ToLower(name), q) || !caps.Searchable(name) {
			continue
		}
		results = append(results, ToolSearchResult{
			Name:              name,
			Tags:              []ToolTag{TagMCP},
			MinPermission:     PermissionMutating,
			PermissionAllowed: true,
		})
	}

	sort.SliceStable(results, func(i, j int) bool { return !last[results[i].Name] && last[results[j].Name] })

	return results
}

// ToolSearchResult represents a search result for tool discovery.
type ToolSearchResult struct {
	Name              string    `json:"name"`
	Tags              []ToolTag `json:"tags"`
	MinPermission     string    `json:"min_permission"`
	PermissionAllowed bool      `json:"allowed"`
}

// DeferredToolsAware is implemented by tools that can receive the list of
// deferred (not-yet-loaded) tools so they can advertise them in their description.
type DeferredToolsAware interface {
	SetDeferredTools(names []string)
}

// SetDeferredTools sets the list of available-but-not-loaded tools so the
// description can advertise them to the LLM.
func (t *loadToolTool) SetDeferredTools(names []string) {
	t.deferredTools = names
}
