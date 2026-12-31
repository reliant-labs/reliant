// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"encoding/json"
	"fmt"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"google.golang.org/protobuf/types/known/structpb"
)

// Template evaluation uses the CEL context defined in cel_env.go.
// Data from triggering nodes is accessed via nodes.<node_id>.* namespace

// isPureExpressionWithWhitespace checks if the input string contains only a single
// template expression surrounded by optional whitespace. This handles YAML literal
// blocks (|) that add trailing newlines.
//
// Examples that return true:
//   - "{{expr}}"           - exact match, no whitespace
//   - "{{expr}}\n"         - trailing newline from YAML |
//   - "  {{expr}}  \n"     - whitespace on both sides
//   - "{{\n  expr\n}}\n"   - multiline CEL with trailing newline
//
// Examples that return false:
//   - "prefix {{expr}}"    - non-whitespace before
//   - "{{expr}} suffix"    - non-whitespace after
//   - "{{a}} {{b}}"        - multiple expressions (handled by caller)
func isPureExpressionWithWhitespace(input string, match wfcel.TemplateMatch) bool {
	// Check that any text BEFORE the expression is only whitespace
	if match.Start > 0 {
		before := input[:match.Start]
		if strings.TrimSpace(before) != "" {
			return false
		}
	}

	// Check that any text AFTER the expression is only whitespace
	if match.End < len(input) {
		after := input[match.End:]
		if strings.TrimSpace(after) != "" {
			return false
		}
	}

	return true
}

// valueToInterpolatedString converts a value to a string for template interpolation.
// Arrays/slices are joined with commas (useful for spawn:workflow({{presets}}) syntax).
// Other types use their default string representation.
func valueToInterpolatedString(value interface{}) string {
	if value == nil {
		return ""
	}

	// Handle slices/arrays - join with commas
	switch v := value.(type) {
	case []string:
		return strings.Join(v, ",")
	case []interface{}:
		parts := make([]string, len(v))
		for i, elem := range v {
			parts[i] = fmt.Sprintf("%v", elem)
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprintf("%v", value)
	}
}

// convertCELToNative recursively converts CEL types to native Go types.
// Delegates to the shared wfcel.ConvertToNative normalizer, which also maps
// CEL null (the structpb.NullValue enum) to Go nil at every nesting level so
// results are safe for JSON marshaling and structpb.NewStruct/NewValue.
func convertCELToNative(v interface{}) interface{} {
	return wfcel.ConvertToNative(v)
}

// EvaluateNodeConfig evaluates node config using wfcel.ResolveCELFields.
// This walks the proto node message, finds all CelX wrapper fields with
// expr set, evaluates them, and sets the literal value.
// Returns a resolved proto node with concrete values.
//
// Uses EXPLICIT NAMESPACE MODEL:
// - workflow.*: Workflow metadata (id, name only)
// - inputs.*: User-provided inputs (thread, auto_approve, etc.)
// - nodes.*: Step outputs via nodes.<step_id>.<field>
// - iter.*: Loop iteration context (iteration, index, item, key) - only inside loops
// - outputs.*: The enclosing loop's previous-iteration outputs - only inside a loop body
//
// iterContext: Loop iteration context as map. Pass nil when not in a loop.
// loopOutputs: loopBodyOutputs(prev) inside a loop body; nil everywhere else.
// execContext: ExecutionContext for thread/message/loop data.
func EvaluateNodeConfig(
	node *reliantv1.Node,
	nodeOutputs map[string]interface{}, // All completed step outputs for nodes.* namespace
	workflowID string, // workflow.id
	workflowName string, // workflow.name
	inputs map[string]interface{}, // inputs.* namespace
	iterContext map[string]interface{}, // Loop iteration context (nil if not in a loop)
	loopOutputs map[string]interface{}, // Enclosing loop's previous-iteration outputs (non-nil iff inside a loop body)
	execContext *ExecutionContext, // Execution context (thread, message, loop, parent)
) (*reliantv1.Node, error) {
	// Build CEL evaluator using centralized builder.
	// CELContextBuilder implements wfcel.CELEvaluator (EvalString).
	builder := NewCELContextBuilder().
		WithWorkflow(workflowID, workflowName).
		WithInputs(inputs).
		WithNodeOutputs(nodeOutputs)

	if execContext != nil {
		builder = builder.WithExecContext(execContext)
	}
	if iterContext != nil {
		builder = builder.WithIter(iterContextFromMap(iterContext))
	}
	// `outputs` is declared exactly when the caller is inside a loop body and
	// passes the enclosing loop's previous-iteration outputs (loopBodyOutputs:
	// empty at iteration 0). Outside a loop it stays undeclared.
	if loopOutputs != nil {
		builder = builder.WithOutputs(loopOutputs)
	}

	// Apply model defaults for node types that have a model field.
	// The router node uses its model for the routing LLM call; if omitted,
	// fall back to inputs.model — the same convention every call_llm node uses.
	node = applyModelDefault(node)

	// ResolveCELFields walks the proto node message, evaluates all CelX wrapper fields,
	// and returns a deep copy with resolved concrete values.
	resolvedMsg, err := wfcel.ResolveCELFields(node, builder)
	if err != nil {
		return nil, err
	}
	resolvedNode, ok := resolvedMsg.(*reliantv1.Node)
	if !ok {
		return nil, fmt.Errorf("ResolveCELFields returned %T, expected *reliantv1.Node", resolvedMsg)
	}

	// A shell command never runs with an interpolated value missing.
	if err := requireRunCommandValues(node, builder); err != nil {
		return nil, err
	}

	// Post-resolution: populate typed repeated fields from resolved CelString literals.
	// For example, ExecuteToolsArgs.ToolCalls (CelString) resolves to a JSON array string;
	// we parse it into ExecuteToolsArgs.ResolvedToolCalls ([]*ToolCallMsg).
	populateResolvedFields(resolvedNode)

	// A run node's writable_checkouts and readable are plain strings, which ResolveCELFields
	// leaves alone: render the templates in them here (a per-run directory a
	// step before printed), so the sandbox keeps the directory the workflow
	// meant rather than a literal "{{ ... }}" path that keeps nothing.
	if err := resolveRunPaths(resolvedNode, builder); err != nil {
		return nil, err
	}

	// A call_llm node's messages are plain strings too, and validation checks
	// their templates as templates: render them, so the model reads the value
	// rather than a literal "{{ nodes.x.response_text }}".
	if err := resolveCallLLMMessages(resolvedNode, builder); err != nil {
		return nil, err
	}

	// Resolve ResponseTool schema CEL expressions. The schema field is a
	// google.protobuf.Struct which ResolveCELFields skips. The YAML parser stores
	// CEL expressions as a sentinel Struct with key "__cel_expr__"; evaluate it now.
	resolveResponseToolSchema(resolvedNode, builder)

	// Same sentinel, same reason, for tools_config.tools — a map whose values
	// are Structs. This is the path a PRESET's tool parameters travel: the
	// workflow declares `tools: "{{inputs.tool_params}}"` once, and whatever
	// the preset put at that key becomes the per-tool bindings.
	resolveToolsConfigTools(resolvedNode)

	// The connections the node names become bindings of each named
	// integration's tools' `connection` parameter, here in workflow code, so
	// the activity that runs the turn receives them as ordinary bindings.
	if err := expandAgentConnections(resolvedNode); err != nil {
		return nil, err
	}

	return resolvedNode, nil
}

// defaultModelExpr is the CEL expression used when a node's model field is not set.
// This matches the convention used by all call_llm nodes: model: "{{inputs.model}}".
var defaultModelExpr = &reliantv1.CelModelSelector{
	Value: &reliantv1.CelModelSelector_Expr{Expr: "{{inputs.model}}"},
}

// applyModelDefault returns a node with model defaults applied for node types
// that have a model field. If the model is already set, the original node is
// returned unmodified. Otherwise the default expression is set on the node so
// that ResolveCELFields can evaluate it normally.
// NOTE: This mutates the input node's args. This is safe because
// ResolveCELFields deep-copies the node before resolution, and setting an
// idempotent default expression is harmless on repeated calls.
func applyModelDefault(node *reliantv1.Node) *reliantv1.Node {
	switch node.GetType() {
	case model.NodeTypeRouter:
		if args := node.GetRouter(); args != nil && !model.CelModelSelectorIsSet(args.GetModel()) {
			args.Model = defaultModelExpr
		}
	}
	return node
}

// resolveResponseToolSchema unwraps the "__cel_expr__" sentinel from ResponseTool.Schema.
//
// The YAML parser stores CEL schema expressions (e.g. "{{inputs.response_schema}}")
// as a sentinel Struct: {"__cel_expr__": "{{inputs.response_schema}}"}.
//
// ResolveCELFields walks into google.protobuf.Struct via resolveStructPBValueTemplates
// and evaluates the CEL string, producing: {"__cel_expr__": {resolved map}}.
// The key persists — this function unwraps it.
func resolveResponseToolSchema(node *reliantv1.Node, builder *CELContextBuilder) {
	callLLMArgs := node.GetCallLlm()
	if callLLMArgs == nil {
		return
	}
	rt := callLLMArgs.GetResponseTool()
	if rt == nil || rt.GetSchema() == nil {
		return
	}
	schemaMap := rt.GetSchema().AsMap()
	sentinelVal, hasSentinel := schemaMap["__cel_expr__"]
	if !hasSentinel {
		return // Not a sentinel — it's a real schema
	}

	var resultMap map[string]interface{}

	switch v := sentinelVal.(type) {
	case map[string]interface{}:
		// ResolveCELFields already evaluated the expression; unwrap it.
		resultMap = v
	case string:
		// Expression wasn't resolved yet (shouldn't happen, but handle it).
		result, err := builder.EvalString(v)
		if err != nil {
			rt.Schema = nil
			return
		}
		var ok bool
		resultMap, ok = result.(map[string]interface{})
		if !ok {
			rt.Schema = nil
			return
		}
	default:
		rt.Schema = nil
		return
	}

	if s, err := structpb.NewStruct(resultMap); err == nil {
		rt.Schema = s
	} else {
		rt.Schema = nil
	}
}

// resolveToolsConfigTools unwraps the "__cel_expr__" sentinel from
// tools_config.tools, in either of the two places the parser can put it.
//
// ResolveCELFields has already EVALUATED the expression by the time this runs —
// it walks into google.protobuf.Struct values — so the work here is structural:
// a map whose shape came from an expression cannot be built until that
// expression has a value.
//
//	tools: "{{inputs.tool_params}}"          → whole map is one sentinel entry
//	tools: {generate_image: "{{inputs.x}}"}  → one tool's params are a sentinel
//
// A malformed or non-object result drops that entry rather than failing the
// node. The binding it would have produced is optional by construction — every
// tool must work with zero bindings — so refusing to run the whole turn over a
// preset key that resolved to the wrong shape would trade a missing refinement
// for a dead workflow. applyToolBindings logs what it could not apply.
func resolveToolsConfigTools(node *reliantv1.Node) {
	callLLMArgs := node.GetCallLlm()
	if callLLMArgs == nil {
		return
	}
	toolsConfig := callLLMArgs.GetToolsConfig()
	if toolsConfig == nil || len(toolsConfig.GetTools()) == 0 {
		return
	}

	tools := toolsConfig.GetTools()

	// Whole-map form. The parser stored {"__cel_expr__": "<expr>"} as the map's
	// only ENTRY, whose Struct in turn has "__cel_expr__" as its only FIELD.
	// ResolveCELFields replaced that field's value in place, so the resolved
	// tool→params mapping is nested two levels down — under the sentinel key
	// inside the sentinel entry, not spread across the entry's fields.
	if sentinel, ok := tools[wfyaml.CELExprSentinelKey]; ok && len(tools) == 1 {
		resolved := make(map[string]*structpb.Struct)
		for toolName, value := range sentinel.GetFields()[wfyaml.CELExprSentinelKey].GetStructValue().GetFields() {
			if params := value.GetStructValue(); params != nil {
				resolved[toolName] = params
			}
		}
		toolsConfig.Tools = resolved
		return
	}

	// Per-tool form: each entry may independently be a sentinel.
	for toolName, params := range tools {
		sentinelVal, ok := params.GetFields()[wfyaml.CELExprSentinelKey]
		if !ok || len(params.GetFields()) != 1 {
			continue
		}
		if inner := sentinelVal.GetStructValue(); inner != nil {
			tools[toolName] = inner
			continue
		}
		delete(tools, toolName)
	}
}

// expandAgentConnections turns a call_llm node's resolved `connections`
// argument ({github: <connection id>}) into bindings of the `connection`
// parameter of every agent tool of each named integration
// (namedconn.Bindings, written into tools_config.tools), and leaves
// connections holding only the names in effect, as strings.
//
// Bindings are the carrier because every activity worker release applies
// them: one that predates the argument still hides the parameter from the
// model, merges the named id into each call, and resolves that id with no
// fall-back to the run owner's default connection or a delegated authority.
// A name never degrades to "whatever the owner has". (A workflow worker that
// predates the argument refuses the definition at parse: an unknown call_llm
// argument is an error.)
//
// The whole map may arrive as one expression ("{{ inputs.connections }}"),
// stored as the CEL sentinel and already evaluated here: it must resolve to
// an object (null names nothing). A value that resolves to null or "" names
// nothing for its integration. Anything else unreadable fails the node, as
// does a per-tool `connection` binding that names a different connection than
// the node names for that tool's integration: the node meant to pin an
// identity, and running it as another one is never the answer.
func expandAgentConnections(node *reliantv1.Node) error {
	args := node.GetCallLlm()
	if args == nil || len(args.GetConnections()) == 0 {
		return nil
	}
	values := args.GetConnections()
	if sentinel, ok := values[wfyaml.CELExprSentinelKey]; ok && len(values) == 1 {
		switch k := sentinel.GetKind().(type) {
		case *structpb.Value_StructValue:
			values = k.StructValue.GetFields()
		case nil, *structpb.Value_NullValue:
			values = nil
		default:
			return fmt.Errorf("connections: the expression must resolve to an object of integration id to connection id, got %v", sentinel.AsInterface())
		}
	}
	named, err := namedconn.FromValues(values)
	if err != nil {
		return err
	}
	args.Connections = make(map[string]*structpb.Value, len(named))
	for integrationID, connectionID := range named {
		args.Connections[integrationID] = structpb.NewStringValue(connectionID)
	}
	if len(named) == 0 {
		return nil
	}
	if args.ToolsConfig == nil {
		args.ToolsConfig = &reliantv1.ToolsConfig{}
	}
	toolsConfig := args.ToolsConfig
	if toolsConfig.Tools == nil {
		toolsConfig.Tools = map[string]*structpb.Struct{}
	}
	for tool, connectionID := range namedconn.Bindings(named) {
		params := toolsConfig.Tools[tool]
		if params == nil {
			params = &structpb.Struct{Fields: map[string]*structpb.Value{}}
			toolsConfig.Tools[tool] = params
		}
		if params.Fields == nil {
			params.Fields = map[string]*structpb.Value{}
		}
		if bound, ok := params.Fields[namedconn.Param]; ok && bound.GetStringValue() != connectionID {
			integrationID, _ := namedconn.IntegrationOf(tool)
			return fmt.Errorf("tools_config.tools.%s.connection names a different connection than connections.%s: name it once", tool, integrationID)
		}
		params.Fields[namedconn.Param] = structpb.NewStringValue(connectionID)
	}
	return nil
}

// populateResolvedFields parses resolved CelString literals into typed repeated fields.
// After CEL resolution, some node types have CelString fields that evaluate to JSON array
// strings (e.g. ExecuteToolsArgs.ToolCalls → "[{\"id\":\"...\"}]"). The corresponding
// typed repeated fields (e.g. ResolvedToolCalls) need to be populated from these literals.
func populateResolvedFields(node *reliantv1.Node) {
	if etArgs := node.GetExecuteTools(); etArgs != nil {
		populateExecuteToolsResolved(etArgs)
	}
	if smArgs := node.GetSaveMessageNode(); smArgs != nil {
		populateSaveMessageResolved(smArgs)
	}
}

// populateSaveMessageResolved copies CelString literal values into the resolved scalar fields.
// For standalone save_message nodes, the CEL resolver populates CelString wrapper fields
// (role, content, display_style) but the activity handler reads the resolved_* scalar fields.
func populateSaveMessageResolved(args *reliantv1.SaveMessageNodeArgs) {
	if args.ResolvedRole == "" {
		args.ResolvedRole = model.CelStringValue(args.GetRole())
	}
	if args.ResolvedContent == "" {
		args.ResolvedContent = model.CelStringValue(args.GetContent())
	}
	if args.ResolvedDisplayStyle == "" {
		args.ResolvedDisplayStyle = model.CelStringValue(args.GetDisplayStyle())
	}

	// Parse ToolCalls CelString into ResolvedToolCalls.
	if len(args.GetResolvedToolCalls()) == 0 {
		toolCallsJSON := model.CelStringValue(args.GetToolCalls())
		if toolCallsJSON != "" {
			var rawToolCalls []json.RawMessage
			if err := json.Unmarshal([]byte(toolCallsJSON), &rawToolCalls); err == nil {
				for _, raw := range rawToolCalls {
					var tc struct {
						ID               string `json:"id"`
						Name             string `json:"name"`
						Input            string `json:"input"`
						ThoughtSignature string `json:"thought_signature"`
					}
					if err := json.Unmarshal(raw, &tc); err != nil {
						continue
					}
					if tc.ID == "" || tc.Name == "" {
						continue
					}
					args.ResolvedToolCalls = append(args.ResolvedToolCalls, &reliantv1.ToolCallMsg{
						Id:               tc.ID,
						Name:             tc.Name,
						Input:            tc.Input,
						ThoughtSignature: tc.ThoughtSignature,
					})
				}
			}
		}
	}

	// Parse ToolResults CelString into ResolvedToolResults.
	if len(args.GetResolvedToolResults()) == 0 {
		toolResultsJSON := model.CelStringValue(args.GetToolResults())
		if toolResultsJSON != "" {
			var rawToolResults []json.RawMessage
			if err := json.Unmarshal([]byte(toolResultsJSON), &rawToolResults); err == nil {
				for _, raw := range rawToolResults {
					var tr struct {
						ToolCallID    string   `json:"tool_call_id"`
						Name          string   `json:"name"`
						Content       string   `json:"content"`
						IsError       bool     `json:"is_error"`
						AttachmentIDs []string `json:"attachment_ids"`
					}
					if err := json.Unmarshal(raw, &tr); err != nil {
						continue
					}
					args.ResolvedToolResults = append(args.ResolvedToolResults, &reliantv1.ToolResultMsg{
						ToolCallId:    tr.ToolCallID,
						Name:          tr.Name,
						Content:       strings.ToValidUTF8(tr.Content, "\uFFFD"),
						IsError:       tr.IsError,
						AttachmentIds: tr.AttachmentIDs,
					})
				}
			}
		}
	}

	// Parse Attachments CelString into ResolvedAttachments.
	if len(args.GetResolvedAttachments()) == 0 {
		attachmentsJSON := model.CelStringValue(args.GetAttachments())
		if attachmentsJSON != "" {
			var attachments []string
			if err := json.Unmarshal([]byte(attachmentsJSON), &attachments); err == nil {
				args.ResolvedAttachments = attachments
			}
		}
	}
}

// populateExecuteToolsResolved parses the ToolCalls CelString literal into ResolvedToolCalls.
func populateExecuteToolsResolved(args *reliantv1.ExecuteToolsArgs) {
	// Only populate if ResolvedToolCalls is empty and ToolCalls has a literal value.
	if len(args.GetResolvedToolCalls()) > 0 {
		return
	}

	toolCallsJSON := model.CelStringValue(args.GetToolCalls())
	if toolCallsJSON == "" {
		return
	}

	// Parse the JSON array of tool call objects.
	var rawToolCalls []json.RawMessage
	if err := json.Unmarshal([]byte(toolCallsJSON), &rawToolCalls); err != nil {
		// Not a JSON array — might be a single tool call or invalid.
		return
	}

	for _, raw := range rawToolCalls {
		var tc struct {
			ID                    string `json:"id"`
			Name                  string `json:"name"`
			Input                 string `json:"input"`
			ThoughtSignature      string `json:"thought_signature"`
			AdvertisedGroupFolder string `json:"advertised_group_folder"`
		}
		if err := json.Unmarshal(raw, &tc); err != nil {
			continue
		}
		if tc.ID == "" || tc.Name == "" {
			continue
		}
		msg := &reliantv1.ToolCallMsg{
			Id:                    tc.ID,
			Name:                  tc.Name,
			Input:                 tc.Input,
			ThoughtSignature:      tc.ThoughtSignature,
			AdvertisedGroupFolder: tc.AdvertisedGroupFolder,
		}
		args.ResolvedToolCalls = append(args.ResolvedToolCalls, msg)
	}
}

// resolveRunPaths renders each `{{ }}` template in a run node's
// writable_checkouts and readable.
func resolveRunPaths(node *reliantv1.Node, builder *CELContextBuilder) error {
	run := node.GetRun()
	if run == nil {
		return nil
	}
	var err error
	if run.WritableCheckouts, err = renderRunPaths(node.GetId(), "writable_checkouts", run.GetWritableCheckouts(),
		"a credentials-none command would keep nothing it writes there", builder); err != nil {
		return err
	}
	run.Readable, err = renderRunPaths(node.GetId(), "readable", run.GetReadable(),
		"a command with files: own would not see what it was meant to read", builder)
	return err
}

// renderRunPaths renders one of the two lists. An entry that renders a list
// contributes each element; one that renders empty fails the node: a
// credentials-none command that was meant to keep a directory would otherwise
// run keeping nothing, and lose what it hands the next step.
func renderRunPaths(nodeID, field string, entries []string, otherwise string, builder *CELContextBuilder) ([]string, error) {
	if len(entries) == 0 {
		return entries, nil
	}
	out := make([]string, 0, len(entries))
	for i, entry := range entries {
		if !strings.Contains(entry, "{{") {
			out = append(out, entry)
			continue
		}
		value, err := builder.EvalString(entry)
		if err != nil {
			return nil, fmt.Errorf("run node %q: %s[%d] %q: %w", nodeID, field, i, entry, err)
		}
		var rendered []string
		switch v := convertCELToNative(value).(type) {
		case []interface{}:
			for _, e := range v {
				rendered = append(rendered, valueToInterpolatedString(e))
			}
		case []string:
			rendered = v
		default:
			rendered = []string{valueToInterpolatedString(v)}
		}
		for _, r := range rendered {
			if strings.TrimSpace(r) == "" {
				return nil, fmt.Errorf("run node %q: %s[%d] %q rendered empty, so its command was not run: %s",
					nodeID, field, i, entry, otherwise)
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// resolveCallLLMMessages renders the templates in a call_llm node's
// messages[].content and messages[].role, plain strings that ResolveCELFields
// leaves alone. Validation has always checked them as templates
// (validation/cel_sites.go), so a workflow that saves already has templates
// that compile there; a message without "{{" is sent exactly as written.
// Messages a router builds in Go never come through here.
func resolveCallLLMMessages(node *reliantv1.Node, builder *CELContextBuilder) error {
	args := node.GetCallLlm()
	if args == nil {
		return nil
	}
	render := func(i int, field, raw string) (string, error) {
		if !strings.Contains(raw, "{{") {
			return raw, nil
		}
		value, err := builder.EvalString(raw)
		if err != nil {
			return "", fmt.Errorf("call_llm node %q: messages[%d].%s %q: %w", node.GetId(), i, field, raw, err)
		}
		// As a system_prompt renders: text as is, anything else as JSON.
		native := convertCELToNative(value)
		if s, ok := native.(string); ok {
			return s, nil
		}
		data, err := json.Marshal(native)
		if err != nil {
			return "", fmt.Errorf("call_llm node %q: messages[%d].%s %q: cannot render %T as text: %w", node.GetId(), i, field, raw, native, err)
		}
		return string(data), nil
	}
	for i, msg := range args.GetMessages() {
		content, err := render(i, "content", msg.GetContent())
		if err != nil {
			return err
		}
		role, err := render(i, "role", msg.GetRole())
		if err != nil {
			return err
		}
		msg.Content, msg.Role = content, role
	}
	return nil
}
