package tools

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// MCPToolAdapter adapts an MCP tool to the internal Tool interface.
type MCPToolAdapter struct {
	projectPath string
	serverName  string
	tool        mcp.Tool

	// Cached schema
	schema *jsonschema.Schema
}

// NewMCPToolAdapter creates a new adapter for an MCP tool.
func NewMCPToolAdapter(serverName string, tool mcp.Tool) (*MCPToolAdapter, error) {
	if err := validateMCPLogicalServerName(serverName); err != nil {
		return nil, err
	}

	adapter := &MCPToolAdapter{
		serverName: strings.TrimSpace(serverName),
		tool:       tool,
	}

	adapter.parseSchema()
	return adapter, nil
}

// NewProjectMCPToolAdapter creates a project-scoped adapter for an MCP tool.
func NewProjectMCPToolAdapter(projectPath, serverName string, tool mcp.Tool) (*MCPToolAdapter, error) {
	if err := validateMCPLogicalServerName(serverName); err != nil {
		return nil, err
	}

	adapter := &MCPToolAdapter{
		projectPath: projectPath,
		serverName:  strings.TrimSpace(serverName),
		tool:        tool,
	}

	adapter.parseSchema()
	return adapter, nil
}

// Name returns the tool name with server prefix to avoid conflicts.
func (a *MCPToolAdapter) Name() string {
	return fmt.Sprintf("mcp__%s__%s", a.serverName, a.tool.Name)
}

// MCPServer is the logical name of the MCP server the tool belongs to: the
// <server> of its name, exactly (a server name may itself contain "__").
func (a *MCPToolAdapter) MCPServer() string { return a.serverName }

// Description returns the tool description.
func (a *MCPToolAdapter) Description() string {
	desc := a.tool.Description
	if desc == "" {
		desc = fmt.Sprintf("MCP tool from %s", a.serverName)
	}
	if spec, ok := daemonSavedMCPOutputs[a.serverName][a.tool.Name]; ok {
		desc += daemonSavedOutputNote(spec)
	}
	return fmt.Sprintf("%s [via MCP:%s]", desc, a.serverName)
}

// RequiresPermission returns permission requirements for the MCP tool.
func (a *MCPToolAdapter) RequiresPermission(_ *rctx.ToolContext, _ ToolCall) (bool, error) {
	return true, nil
}

// ParamSchema returns the JSON schema for the tool parameters.
func (a *MCPToolAdapter) ParamSchema() *jsonschema.Schema {
	return a.schema
}

// Run executes the MCP tool and returns the result.
func (a *MCPToolAdapter) Run(toolCtx *rctx.ToolContext, params ToolCall) (ToolResponse, error) {
	logging.Debug("Executing MCP tool",
		"server", a.serverName,
		"tool", a.tool.Name,
		"id", params.ID)

	var arguments map[string]interface{}
	if params.Input != "" {
		if err := json.Unmarshal([]byte(params.Input), &arguments); err != nil {
			logging.Warn("Failed to parse tool arguments", "server", a.serverName, "tool", a.tool.Name, "id", params.ID, "error", err, "input_len", len(params.Input))
			return NewTextErrorResponse(fmt.Sprintf("Failed to parse arguments: %v", err)), nil
		}
	}

	runtime := runtimeFromToolContext(toolCtx)
	if runtime == nil {
		return NewTextErrorResponse("MCP runtime is not configured for this execution"), nil
	}

	// A destination path the server would have to write itself is the
	// daemon's to write instead (mcp_file_output.go): the shared server's
	// notion of where it may write is not this chat's.
	saveSpec, savePath, arguments, saving := a.daemonSavedOutputFor(arguments)
	if saving {
		if toolCtx.Daemon == nil {
			return NewTextErrorResponse(fmt.Sprintf(
				"Saving the %s to %s requires a connected daemon, and none is available here; omit %s to get it in the response.",
				saveSpec.noun, savePath, saveSpec.pathArg)), nil
		}
		dest, err := resolveSavePath(toolCtx, savePath)
		if err != nil {
			return NewTextErrorResponse(fmt.Sprintf("Can't save the %s: %v", saveSpec.noun, err)), nil
		}
		savePath = dest
	}

	session := mcpSessionKey(toolCtx)

	var (
		result *mcp.ToolResult
		err    error
	)
	if strings.TrimSpace(a.projectPath) != "" {
		result, err = runtime.ProjectCallTool(session, a.projectPath, a.serverName, a.tool.Name, arguments)
	} else {
		result, err = runtime.CallTool(session, a.serverName, a.tool.Name, arguments)
	}
	if err != nil {
		logging.Error("MCP tool execution failed",
			"server", a.serverName,
			"tool", a.tool.Name,
			"error", err)
		return NewTextErrorResponse(fmt.Sprintf("MCP tool error: %v", err)), nil
	}

	if saving {
		return a.saveMCPImageOutput(toolCtx, saveSpec, savePath, result), nil
	}
	return a.convertResult(result), nil
}

// mcpSessionKey identifies the caller whose view of a stateful MCP server must
// stay private. It is the agent THREAD, not the chat: the workflow engine fans
// out several threads inside one chat and it is exactly those siblings that
// were clobbering each other's browser page (see internal/mcp/session.go).
// ChatID is the fallback for a tool call made outside a workflow thread, where
// there is one caller per chat and the chat IS the session.
func mcpSessionKey(toolCtx *rctx.ToolContext) string {
	if toolCtx == nil {
		return ""
	}
	if thread := strings.TrimSpace(toolCtx.Thread); thread != "" {
		return thread
	}
	return strings.TrimSpace(toolCtx.ChatID)
}

func (a *MCPToolAdapter) parseSchema() {
	if a.tool.InputSchema == nil {
		a.schema = &jsonschema.Schema{
			Type:        "object",
			Description: a.Description(),
		}
		return
	}

	normalizedSchema := normalizeSchemaForInvopop(a.tool.InputSchema)
	schemaData, err := json.Marshal(normalizedSchema)
	if err != nil {
		logging.Warn("Failed to marshal MCP tool schema",
			"server", a.serverName,
			"tool", a.tool.Name,
			"error", err)
		a.schema = a.buildLooseFallbackSchema()
		return
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaData, &schema); err != nil {
		logging.Warn("Failed to parse MCP tool schema",
			"server", a.serverName,
			"tool", a.tool.Name,
			"error", err)
		a.schema = a.buildLooseFallbackSchema()
		return
	}

	if schema.Description == "" {
		schema.Description = a.Description()
	}

	a.schema = &schema
}

func (a *MCPToolAdapter) buildLooseFallbackSchema() *jsonschema.Schema {
	description := a.Description()

	propertyNames, requiredNames := extractSchemaHints(a.tool.InputSchema)
	if len(propertyNames) > 0 {
		description += "\n\nPossible argument keys: " + strings.Join(propertyNames, ", ")
	}
	if len(requiredNames) > 0 {
		description += "\nRequired keys: " + strings.Join(requiredNames, ", ")
	}

	return &jsonschema.Schema{
		Type:        "object",
		Description: description,
	}
}

// subschemaMapKeywords are JSON Schema keywords whose values are maps keyed by
// arbitrary names (e.g. property names) pointing at subschemas. Keys inside
// these maps must NOT be interpreted as schema keywords — a property literally
// named "type" is a property name, not the JSON Schema type keyword.
var subschemaMapKeywords = map[string]struct{}{
	"properties":        {},
	"patternProperties": {},
	"$defs":             {},
	"definitions":       {},
	"dependentSchemas":  {},
}

func normalizeSchemaForInvopop(value interface{}) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		normalized := make(map[string]interface{}, len(v))
		for key, raw := range v {
			if key == "type" {
				normalized[key] = normalizeSchemaType(raw)
				continue
			}
			if _, ok := subschemaMapKeywords[key]; ok {
				normalized[key] = normalizeSubschemaMap(raw)
				continue
			}
			normalized[key] = normalizeSchemaForInvopop(raw)
		}
		return normalized
	case []interface{}:
		normalized := make([]interface{}, len(v))
		for i, item := range v {
			normalized[i] = normalizeSchemaForInvopop(item)
		}
		return normalized
	default:
		return value
	}
}

// normalizeSubschemaMap normalizes a map of arbitrary-name -> subschema. The
// map keys are treated as opaque names (never as schema keywords) while each
// value is normalized as a schema.
func normalizeSubschemaMap(raw interface{}) interface{} {
	m, ok := raw.(map[string]interface{})
	if !ok {
		return normalizeSchemaForInvopop(raw)
	}
	normalized := make(map[string]interface{}, len(m))
	for name, sub := range m {
		normalized[name] = normalizeSchemaForInvopop(sub)
	}
	return normalized
}

func validateMCPLogicalServerName(serverName string) error {
	trimmed := strings.TrimSpace(serverName)
	if trimmed == "" {
		return errors.New("MCP server name is required")
	}
	if strings.Contains(trimmed, "::") || strings.Contains(trimmed, "/") {
		return fmt.Errorf("MCP server name invariant violated: %q must be logical-only (no '::' or '/')", trimmed)
	}
	return nil
}

func normalizeSchemaType(raw interface{}) interface{} {
	if arr, ok := raw.([]interface{}); ok {
		stringTypes := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok && s != "" {
				stringTypes = append(stringTypes, s)
			}
		}
		if len(stringTypes) == 0 {
			return "object"
		}

		for _, preferred := range []string{"object", "array", "string", "number", "integer", "boolean"} {
			for _, current := range stringTypes {
				if current == preferred {
					return preferred
				}
			}
		}

		for _, current := range stringTypes {
			if current != "null" {
				return current
			}
		}
		return stringTypes[0]
	}

	if s, ok := raw.(string); ok && s != "" {
		return s
	}

	return "object"
}

func extractSchemaHints(input map[string]interface{}) ([]string, []string) {
	if input == nil {
		return nil, nil
	}

	propertyNames := make([]string, 0)
	if props, ok := input["properties"].(map[string]interface{}); ok {
		for name := range props {
			propertyNames = append(propertyNames, name)
		}
		sort.Strings(propertyNames)
	}

	requiredNames := make([]string, 0)
	if required, ok := input["required"].([]interface{}); ok {
		for _, item := range required {
			if s, ok := item.(string); ok && s != "" {
				requiredNames = append(requiredNames, s)
			}
		}
		sort.Strings(requiredNames)
	}

	return propertyNames, requiredNames
}

// convertResult converts MCP tool result to internal ToolResponse.
func (a *MCPToolAdapter) convertResult(result *mcp.ToolResult) ToolResponse {
	if result == nil || len(result.Content) == 0 {
		return NewTextResponse("Tool executed successfully with no output")
	}

	var contentParts []string
	var binaryParts []message.BinaryContent
	for _, content := range result.Content {
		switch content.Type {
		case "text":
			if content.Text != "" {
				contentParts = append(contentParts, content.Text)
			}
		case "image":
			if content.Data != "" && content.MimeType != "" {
				data, err := base64.StdEncoding.DecodeString(content.Data)
				if err != nil {
					logging.Warn("Failed to decode MCP image data", "error", err)
					contentParts = append(contentParts, fmt.Sprintf("[Image: %s (decode error)]", content.MimeType))
					continue
				}
				binaryParts = append(binaryParts, message.BinaryContent{
					MIMEType: content.MimeType,
					Data:     data,
				})
				contentParts = append(contentParts, fmt.Sprintf("[Image: %s, %s]", content.MimeType, formatFileSize(int64(len(data)))))
			}
		case "resource":
			if content.Text != "" {
				contentParts = append(contentParts, content.Text)
			}
		default:
			if content.Text != "" {
				contentParts = append(contentParts, content.Text)
			}
		}
	}

	responseText := strings.Join(contentParts, "\n")
	if result.IsError {
		return NewTextErrorResponse(responseText)
	}
	if len(binaryParts) > 0 {
		return NewImageResponse(responseText, binaryParts)
	}
	return NewTextResponse(responseText)
}

// MCPToolRegistry manages MCP tools from multiple servers.
type MCPToolRegistry struct {
	runtime     MCPRuntime
	projectPath string
	cache       *MCPToolCache // optional: last-known-good listings across registries
	turn        *MCPReuseKey  // what the turn runs under; nil where no machine is told apart
	tools       map[string]Tool
	source      MCPToolsSource
	staleAge    time.Duration
	// listed and report are the last successful listing as the machine gave
	// it; report is nil when the runtime cannot say how each server answered.
	listed map[string][]mcp.Tool
	report *mcp.ListReport
	mu     sync.RWMutex
}

// NewMCPToolRegistry creates a new MCP tool registry.
func NewMCPToolRegistry(runtime MCPRuntime, projectPath string) *MCPToolRegistry {
	return &MCPToolRegistry{
		runtime:     runtime,
		projectPath: projectPath,
		tools:       make(map[string]Tool),
		source:      MCPToolsNone,
	}
}

// WithCache makes the registry serve the cache's last successful listing when
// a fresh one cannot be obtained, and record every success in it.
func (r *MCPToolRegistry) WithCache(cache *MCPToolCache) *MCPToolRegistry {
	r.cache = cache
	return r
}

// cacheKey is what determines the listing: the project scope, whoever the
// runtime says it is asking as, and the turn's machine and org. A runtime that
// cannot say who it is is not cached, nor a turn whose machine is not known.
func (r *MCPToolRegistry) cacheKey() (mcpToolCacheKey, bool) {
	if r.cache == nil {
		return mcpToolCacheKey{}, false
	}
	ident, ok := r.runtime.(MCPListIdentity)
	if !ok {
		return mcpToolCacheKey{}, false
	}
	id := ident.MCPListIdentity()
	if id == "" {
		return mcpToolCacheKey{}, false
	}
	key := mcpToolCacheKey{scope: strings.TrimSpace(r.projectPath), identity: id}
	if r.turn != nil {
		if r.turn.MachineID == "" {
			return mcpToolCacheKey{}, false
		}
		key.machine, key.org = r.turn.MachineID, r.turn.OrgID
	}
	return key, true
}

// RefreshTools updates the registry with current MCP tools.
//
// Only a listing that succeeds changes what the registry holds. When it fails
// the registry serves the last successful listing for the same scope and
// identity, if there is one, and the error is still returned so the caller can
// log it.
func (r *MCPToolRegistry) RefreshTools() error {
	logging.Debug("Refreshing MCP tool registry")

	var (
		serverTools map[string][]mcp.Tool
		report      *mcp.ListReport
		err         error
	)
	reporter, reports := r.runtime.(MCPListReporter)
	switch {
	case strings.TrimSpace(r.projectPath) == "":
		serverTools, err = r.runtime.ListAllTools()
	case reports:
		var rep mcp.ListReport
		serverTools, rep, err = reporter.ListProjectToolsReport(r.projectPath)
		report = &rep
	default:
		serverTools, err = r.runtime.ListProjectTools(r.projectPath)
	}
	if err != nil {
		err = fmt.Errorf("failed to list MCP tools: %w", err)
		r.serveLastKnownGood()
		return err
	}

	newTools, err := r.buildAdaptersFromServerTools(serverTools)
	if err != nil {
		r.serveLastKnownGood()
		return err
	}

	// A turn's listing is recorded by ListMCPToolSet, once it is known that
	// the turn's machine is still the one that answered.
	if key, ok := r.cacheKey(); ok && r.turn == nil {
		r.cache.put(key, serverTools)
	}
	r.mu.Lock()
	r.tools = newTools
	r.source = MCPToolsLive
	r.staleAge = 0
	r.listed, r.report = serverTools, report
	r.mu.Unlock()

	if len(newTools) > 0 {
		logging.Debug("MCP tool registry refreshed", "count", len(newTools))
	}
	return nil
}

// serveLastKnownGood loads the cached listing after a failed refresh. With
// nothing cached the registry keeps whatever it already held.
func (r *MCPToolRegistry) serveLastKnownGood() {
	r.mu.Lock()
	defer r.mu.Unlock()
	key, ok := r.cacheKey()
	if !ok {
		r.source = MCPToolsNone
		return
	}
	cached, age, ok := r.cache.get(key)
	if !ok {
		r.source = MCPToolsNone
		return
	}
	adapters, err := r.buildAdaptersFromServerTools(cached)
	if err != nil {
		r.source = MCPToolsNone
		return
	}
	r.tools = adapters
	r.source = MCPToolsStale
	r.staleAge = age
}

func (r *MCPToolRegistry) buildAdaptersFromServerTools(serverTools map[string][]mcp.Tool) (map[string]Tool, error) {
	newTools := make(map[string]Tool)

	serverNames := make([]string, 0, len(serverTools))
	for serverName := range serverTools {
		serverNames = append(serverNames, serverName)
	}
	sort.Strings(serverNames)

	loggedDuplicateNames := make(map[string]bool)
	for _, serverName := range serverNames {
		toolsForServer := append([]mcp.Tool(nil), serverTools[serverName]...)
		sort.Slice(toolsForServer, func(i, j int) bool {
			if toolsForServer[i].Name == toolsForServer[j].Name {
				return toolsForServer[i].Description < toolsForServer[j].Description
			}
			return toolsForServer[i].Name < toolsForServer[j].Name
		})
		if err := validateMCPLogicalServerName(serverName); err != nil {
			return nil, fmt.Errorf("invalid MCP server identifier from manager list (project=%q): %w", r.projectPath, err)
		}
		for _, tool := range toolsForServer {
			var (
				adapter *MCPToolAdapter
				err     error
			)
			if strings.TrimSpace(r.projectPath) != "" {
				adapter, err = NewProjectMCPToolAdapter(r.projectPath, serverName, tool)
			} else {
				adapter, err = NewMCPToolAdapter(serverName, tool)
			}
			if err != nil {
				return nil, fmt.Errorf("failed to build MCP adapter (server=%q tool=%q): %w", serverName, tool.Name, err)
			}
			toolName := adapter.Name()
			if _, exists := newTools[toolName]; exists {
				if !loggedDuplicateNames[toolName] {
					logging.Warn("Pruned duplicate MCP tool name deterministically",
						"name", toolName,
						"keptFromOrder", "lexicographically-first-server")
					loggedDuplicateNames[toolName] = true
				}
				continue
			}

			newTools[toolName] = adapter
			logging.Debug("Registered MCP tool",
				"name", toolName,
				"server", serverName,
				"original", tool.Name)
		}
	}

	return newTools, nil
}

// GetTools returns all MCP tools as Tool interfaces.
func (r *MCPToolRegistry) GetTools() []Tool {
	return r.GetToolSet().Tools
}

// GetToolSet refreshes the registry and returns its tools, sorted by name,
// with where they came from.
func (r *MCPToolRegistry) GetToolSet() MCPToolSet {
	err := r.RefreshTools()
	if err != nil {
		r.mu.RLock()
		logging.Warn("Failed to refresh MCP tools", "error", err,
			"mcpToolsSource", string(r.source), "toolCount", len(r.tools),
			"staleAgeSec", int(r.staleAge.Seconds()))
		r.mu.RUnlock()
	}
	return r.toolSet()
}

// toolSet is what the registry holds, sorted by name.
func (r *MCPToolRegistry) toolSet() MCPToolSet {
	r.mu.RLock()
	defer r.mu.RUnlock()

	tools := make([]Tool, 0, len(r.tools))
	for _, tool := range r.tools {
		tools = append(tools, tool)
	}

	sort.Slice(tools, func(i, j int) bool {
		return tools[i].Name() < tools[j].Name()
	})

	return MCPToolSet{Tools: tools, Source: r.source, StaleAge: r.staleAge}
}

// GetTool returns a specific MCP tool by name.
func (r *MCPToolRegistry) GetTool(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	tool, exists := r.tools[name]
	return tool, exists
}
