// Package reference provides workflow schema reference documentation.
//
// Data is populated from proto descriptors at init() time. The proto
// annotations ([(reliant)]) are the single source of truth for field
// descriptions, enum values, UI hints, and other metadata.
//
// This package is consumed by:
//   - tools/docgen/types (types reference markdown)
//   - tools/docgen/assembler (workflow builder prompt)
//   - tools/docgen/celref (CEL reference code generation)
//   - tools/docgen/refcheck (reference data validation)
//   - llm/tools (runtime schema queries)
//
// Registry/lookup-table package: CELNamespaces, CELFunctions and CELHelperTypes
// are slices populated once by this package's own init() from proto descriptors
// and read-only thereafter. A getter would return the same slice header, so it
// moves the mutation surface without narrowing it — and every consumer above
// reads the tables directly by name.
//
//forge:exclude-contract: workflow schema reference data populated from proto descriptors at init; data
package reference

import (
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// =============================================================================
// CEL TYPES
// =============================================================================

// CELNamespace describes a namespace accessible in CEL expressions.
type CELNamespace struct {
	Name        string
	Description string
	IsDynamic   bool
	Fields      []CELField
}

// CELField describes a field within a CEL namespace.
type CELField struct {
	Name        string
	Type        string
	Description string
}

// CELFunction describes a custom CEL function.
type CELFunction struct {
	Name        string
	Signature   string
	Description string
	Example     string
}

// CELHelperType describes a nested/helper type used in node outputs.
type CELHelperType struct {
	Name        string
	Description string
	AccessPath  string
	Fields      []CELField
}

// CELNamespaces is the list of available CEL namespaces.
var CELNamespaces []CELNamespace

// CELFunctions is the list of available custom CEL functions.
var CELFunctions []CELFunction

// CELHelperTypes is the list of helper types used in node outputs.
var CELHelperTypes []CELHelperType

// GetCELHelperType returns info about a specific helper type.
func GetCELHelperType(name string) (CELHelperType, bool) {
	for _, ht := range CELHelperTypes {
		if ht.Name == name {
			return ht, true
		}
	}
	return CELHelperType{}, false
}

// =============================================================================
// NODE TYPES
// =============================================================================

// NodeTypeInfo contains documentation for a node type.
type NodeTypeInfo struct {
	Name         string
	TypeName     string
	Summary      string
	Description  string
	Example      string
	Fields       []NodeFieldInfo
	OutputFields []NodeFieldInfo
}

// NodeFieldInfo contains documentation for a node field.
type NodeFieldInfo struct {
	Name        string
	Type        string
	Required    bool
	Description string
	EnumValues  []string
	// Example is what a value looks like, as YAML would hold it.
	Example string
	// TypeHint names the kind of value when Type undersells it.
	TypeHint string
}

// nodeTypes is the registry of node type documentation.
var nodeTypes = make(map[string]NodeTypeInfo)

// ListNodeTypes returns all registered node type names.
func ListNodeTypes() []string {
	names := make([]string, 0, len(nodeTypes))
	for name := range nodeTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetNodeType returns info for a node type by name.
func GetNodeType(name string) (NodeTypeInfo, bool) {
	info, ok := nodeTypes[name]
	return info, ok
}

// =============================================================================
// INPUT TYPES
// =============================================================================

// InputTypeInfo contains documentation for an input type.
type InputTypeInfo struct {
	Name        string
	TypeName    string
	Summary     string
	Description string
	Example     string
	Fields      []InputFieldInfo
}

// InputFieldInfo contains documentation for an input field.
type InputFieldInfo struct {
	Name        string
	Type        string
	Required    bool
	Description string
}

// IntegrationInputTypeName is the registry key documenting every input whose
// type an integration defines. It is not itself a value of `type:`: those are
// written <integration>.<type>.
const IntegrationInputTypeName = "integration"

// inputTypes is the registry of input type documentation.
var inputTypes = make(map[string]InputTypeInfo)

// ListInputTypes returns all registered input type names.
func ListInputTypes() []string {
	names := make([]string, 0, len(inputTypes))
	for name := range inputTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetInputType returns info for an input type by name.
func GetInputType(name string) (InputTypeInfo, bool) {
	info, ok := inputTypes[name]
	return info, ok
}

// =============================================================================
// SHARED TYPES
// =============================================================================

// SharedTypeInfo contains documentation for a shared type.
type SharedTypeInfo struct {
	Name        string
	Summary     string
	Description string
	Example     string
	Fields      []SharedFieldInfo
}

// SharedFieldInfo contains documentation for a shared type field.
type SharedFieldInfo struct {
	Name        string
	Type        string
	Required    bool
	Description string
}

// sharedTypes is the registry of shared type documentation.
var sharedTypes = make(map[string]SharedTypeInfo)

// ListSharedTypes returns all registered shared type names.
func ListSharedTypes() []string {
	names := make([]string, 0, len(sharedTypes))
	for name := range sharedTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetSharedType returns info for a shared type by name.
func GetSharedType(name string) (SharedTypeInfo, bool) {
	info, ok := sharedTypes[name]
	return info, ok
}

// =============================================================================
// INITIALIZATION FROM PROTO DESCRIPTORS
// =============================================================================

func init() {
	populateCELNamespaces()
	populateCELFunctions()
	populateCELHelperTypes()
	populateNodeTypes()
	populateInputTypes()
	populateSharedTypes()
}

// populateCELNamespaces builds namespace info from v2cel constants and wfv2 context types.
func populateCELNamespaces() {
	// Static namespace: workflow — fields from model.WorkflowContext
	CELNamespaces = append(CELNamespaces, CELNamespace{
		Name:        "workflow",
		Description: "Workflow execution context (id, name, path, etc.)",
		IsDynamic:   false,
		Fields: []CELField{
			{Name: "id", Type: "string", Description: "Workflow execution ID (unique per run)"},
			{Name: "name", Type: "string", Description: "Workflow definition name"},
			{Name: "chat_id", Type: "string", Description: "The chat the run belongs to; its page is /workflows/runs/<chat_id>, so a run can link to itself (a GitHub check run's details_url)"},
			{Name: "run_id", Type: "string", Description: "Workflow run ID (Temporal run ID)"},
			{Name: "path", Type: "string", Description: "Absolute working directory of the current scope: the chat's worktree or project, or a sub-workflow's project.path. Reading it in a run with no project directory is an error, not \"\"; test with has(workflow.path)"},
			{Name: "worktree_path", Type: "string", Description: "The chat's worktree, when the current scope runs in it (empty in the project's main checkout)"},
			{Name: "branch", Type: "string", Description: "That worktree's git branch (empty in the project's main checkout, whose branch is not tracked; test with has(workflow.branch))"},
			{Name: "mode", Type: "string", Description: "Execution mode (auto, manual, plan), from inputs.mode"},
			{Name: "continuation", Type: "bool", Description: "True for a run started by a reply in a chat whose previous run had already finished (completed or cancelled): it enters at the graph's entry with the chat's history, as the first run did. False for a launch (a trigger, a schedule, Run now, the chat's first message), a run resumed at its checkpoint, and a message to a run still going. Route on it to answer a follow-up without redoing the first run's work"},
		},
	})

	// Static namespace: iter — fields from model.IterContext
	CELNamespaces = append(CELNamespaces, CELNamespace{
		Name:        "iter",
		Description: "Loop iteration context (iteration count, first/last flags)",
		IsDynamic:   false,
		Fields: []CELField{
			{Name: "iteration", Type: "int", Description: "Current loop iteration (0-indexed)"},
		},
	})

	// Dynamic namespaces — fields depend on the specific workflow
	dynamicNamespaces := []struct {
		name string
		desc string
	}{
		{"inputs", "Workflow input values passed at invocation"},
		{"nodes", "Output from completed nodes (nodes.<id>.<field>)"},
		{"output", "Current activity output (for save_message context)"},
		{"outputs", "Loop iteration outputs for while condition evaluation"},
		{"trigger", "The event that started this run, fixed at launch (trigger.kind, trigger.name, trigger.scheduled_for, trigger.payload.<x>, trigger.sender.{kind,id,display_name,verified}, trigger.origin.{caused_by_reliant,confidence,run_id,workflow,trigger_name,same_workflow,actor,lineage_depth}). When an automation, Run now, or CLI run loads its recorded project snapshot, its run can read optional trigger.launch_definition.{source,path,content_hash} for the root workflow; content_hash is hex SHA-256 of its original bytes. It is absent in filters, ordinary chat starts, later chat runs and old histories. Interactive chats have kind chat.start. A trigger's filter, inputs and prompt can also read trigger.activation.params.<input>, trigger.activation.id and trigger.activation.owner.{user_id,github_id}; nodes cannot"},
		{"thread", "Current thread context (token_count, message_count)"},
		{"failure", "What failed, inside a workflow's on_failure and finally handlers only (failure.node_id, failure.node_path, failure.error, failure.error_code, failure.attempt; in finally every key is empty unless run.status is 'failed'). Undeclared everywhere else"},
		{"run", "How the run ended, inside a workflow's finally handler only (run.status: 'completed', 'failed' or 'cancelled'). Undeclared everywhere else"},
		{"previous", "What the activation's previous run saved with the workflow's carry: (previous.carry.<key>, previous.run_id, previous.status, previous.finished_at, previous.revision). Declared only in a workflow that declares carry; every field may be absent (a first run, a reset, a chat run), so guard reads: previous.?carry.?key.orValue(...)"},
	}

	for _, dn := range dynamicNamespaces {
		CELNamespaces = append(CELNamespaces, CELNamespace{
			Name:        dn.name,
			Description: dn.desc,
			IsDynamic:   true,
		})
	}

	sort.Slice(CELNamespaces, func(i, j int) bool {
		return CELNamespaces[i].Name < CELNamespaces[j].Name
	})
}

// populateCELFunctions defines the custom CEL functions available in workflows.
// These match the functions registered in cel/env.go (Extensions and
// CustomFunctions) plus the CEL standard library's time functions.
func populateCELFunctions() {
	CELFunctions = []CELFunction{
		// Custom functions (registered in cel/env.go)
		{Name: "parseJson", Signature: "parseJson(string) -> dyn", Description: "Parse a JSON string into a dynamic value", Example: "parseJson(nodes.run.stdout)"},
		{Name: "toJson", Signature: "toJson(dyn) -> string", Description: "Serialize a value to a JSON string", Example: "toJson(nodes.llm.tool_calls)"},
		{Name: "untrustedText", Signature: "untrustedText(string[, int]) -> string", Description: "Text an outside party can write (an error message, an alert label, a webhook body) as one plain line: control and invisible characters dropped, backticks neutralized, at most 400 runes (or the given length). Use it on every such value before it goes into a prompt", Example: "untrustedText(trigger.payload.body.title, 120)"},
		{Name: "untrustedJson", Signature: "untrustedJson(dyn[, int]) -> string", Description: "Outside data as compact JSON that is safe to quote in a prompt: every string treated as untrustedText, keys sorted, lists and nesting bounded, and <, > and & escaped so a value cannot close the tag it sits in", Example: "untrustedJson(inputs.alerts[0].labels)"},
		{Name: "untrustedMarkdown", Signature: "untrustedMarkdown(string[, int]) -> string", Description: "A multi-line document (a runbook page, a README) kept as markdown so it can be quoted in a prompt between tags: lines, backticks and code fences kept, control and invisible characters dropped, angle brackets neutralized so it cannot spell a tag or close the one it sits in, at most 8000 runes (or the given length)", Example: "untrustedMarkdown(nodes.page.stdout, 4000)"},
		{Name: "untrustedPage", Signature: "untrustedPage(string[, int]) -> string", Description: "A page an agent wrote for other agents to read, with the telemetry it quotes made inert: the body of each ```telemetry block cleaned like untrustedMarkdown and cut at 2000 runes (or the given length), control and invisible characters dropped everywhere else, an unclosed block closed", Example: "untrustedPage(nodes.agent.response.content)"},
		{Name: "untrustedLeaks", Signature: "untrustedLeaks(string, list[, string]) -> list<string>", Description: "Where a document an agent wrote repeats outside text outside its ```telemetry fences: every run of five words of the quotes (or a whole quote of three or four) found in the document's own words and not already in the base document it revises. Empty when telemetry stayed quoted", Example: "untrustedLeaks(nodes.draft.page, [inputs.issue_title], nodes.current.page)"},
		{Name: "redactPersonal", Signature: "redactPersonal(dyn[, string]) -> dyn", Description: "Text without the personal data and credentials it holds: each email address, IP address, phone number, password, token and key replaced by [email], [ip], [phone] or [credential], and the rest kept, ids, commits, versions, times and code included. Takes a string, or a map or list: every string in it is treated so, and every value under a key such as password is replaced. With a second string, the text the first is a revision of, lines already in it are kept. Use it on text from production (an error message, an alert's labels, what an agent wrote about them) before sending it to an issue tracker or a chat. Give it the whole text and cut after. It matches shapes: it cannot find a person's name or a customer described in words", Example: "untrustedText(redactPersonal(string(inputs.alerts[0].annotations.summary)), 120)"},
		{Name: "redactCredentials", Signature: "redactCredentials(string) -> string", Description: "redactPersonal for credentials only: email addresses, IP addresses and phone numbers are kept. Use it on a document that must keep its contacts", Example: "redactCredentials(nodes.agent.response.page)"},
		{Name: "coalesce", Signature: "coalesce(dyn, dyn) -> dyn", Description: "Return first non-null/non-empty argument", Example: "coalesce(inputs.name, \"default\")"},
		{Name: "getOrDefault", Signature: "getOrDefault(map, key, default) -> dyn", Description: "Safely access a map key with a fallback default value", Example: "getOrDefault(inputs, \"mode\", \"auto\")"},
		{Name: "merge", Signature: "merge(map, map) -> map", Description: "Shallow-merge two maps; keys in the second map win (e.g. pin one setting on a model value)", Example: "merge(inputs.model, {\"thinking_level\": \"high\"})"},
		{Name: "now", Signature: "now() -> string", Description: "Return current time as RFC3339 string", Example: "now()"},
		{Name: "parseDuration", Signature: "parseDuration(string) -> double", Description: "Parse a Go duration string and return seconds as a number", Example: "parseDuration(\"5m\") == 300.0"},
		{Name: "spawn", Signature: "spawn(string, list) -> string", Description: "Generate a spawn directive for a child workflow with presets", Example: "spawn(\"builtin://agent\", [\"general\", \"researcher\"])"},
		// Member string functions: trimPrefix/trimSuffix (cel/env.go), the rest ext.Strings()
		{Name: "trimPrefix", Signature: "string.trimPrefix(string) -> string", Description: "Remove prefix from string", Example: "nodes.run.stdout.trimPrefix(\"Error: \")"},
		{Name: "trimSuffix", Signature: "string.trimSuffix(string) -> string", Description: "Remove suffix from string", Example: "nodes.run.stdout.trimSuffix(\"\\n\")"},
		{Name: "replace", Signature: "string.replace(string, string) -> string", Description: "Replace all occurrences of old with new", Example: "nodes.llm.response_text.replace(\"\\n\", \" \")"},
		{Name: "split", Signature: "string.split(string) -> list(string)", Description: "Split string by separator", Example: "nodes.run.stdout.split(\"\\n\")"},
		{Name: "join", Signature: "list.join(string) -> string", Description: "Join list elements with separator", Example: "[\"a\", \"b\"].join(\", \")"},
		{Name: "format", Signature: "string.format(list) -> string", Description: "Format a string with positional arguments", Example: "\"Hello %s, you have %d items\".format([inputs.name, inputs.count])"},
		{Name: "lowerAscii", Signature: "string.lowerAscii() -> string", Description: "Lower-case the ASCII letters of a string (also upperAscii, trim, indexOf, substring, padLeft, padRight)", Example: "inputs.service.lowerAscii()"},
		{Name: "matches", Signature: "string.matches(regex) -> bool", Description: "True when the string matches the RE2 regular expression anywhere; anchor with ^ and $ to validate a whole value", Example: "inputs.id.matches('^[1-9][0-9]{0,9}$')"},
		// ext.Regex()
		{Name: "regex.extract", Signature: "regex.extract(string, regex) -> optional(string)", Description: "The first match (or its one capture group), or optional.none() when there is none", Example: "regex.extract(inputs.branch, 'issue-(\\\\d+)').orValue('')"},
		{Name: "regex.extractAll", Signature: "regex.extractAll(string, regex) -> list(string)", Description: "Every match of the regex", Example: "regex.extractAll(inputs.text, '#\\\\d+')"},
		{Name: "regex.replace", Signature: "regex.replace(string, regex, replacement) -> string", Description: "Replace every match; \\1 refers to a capture group", Example: "regex.replace(inputs.title, '\\\\s+', ' ')"},
		// ext.Lists()
		{Name: "sort", Signature: "list.sort() -> list", Description: "Sort a list of numbers, strings, timestamps or durations", Example: "[3, 1, 2].sort()"},
		{Name: "sortBy", Signature: "list.sortBy(x, key) -> list", Description: "Sort a list by a key computed per element (stable)", Example: "inputs.leases.sortBy(l, l.created_at)"},
		{Name: "distinct", Signature: "list.distinct() -> list", Description: "Remove duplicates, keeping the first of each", Example: "nodes.files.names.distinct()"},
		{Name: "flatten", Signature: "list.flatten() -> list", Description: "Flatten a list of lists one level", Example: "[[1], [2, 3]].flatten()"},
		{Name: "slice", Signature: "list.slice(start, end) -> list", Description: "The elements from start up to (not including) end", Example: "inputs.items.slice(0, 5)"},
		{Name: "lists.range", Signature: "lists.range(int) -> list(int)", Description: "[0, 1, ..., n-1], at most 100000 long", Example: "lists.range(3)"},
		// ext.Sets()
		{Name: "sets.contains", Signature: "sets.contains(list, list) -> bool", Description: "True when the first list contains every element of the second", Example: "sets.contains(inputs.labels, ['agent:ready'])"},
		{Name: "sets.intersects", Signature: "sets.intersects(list, list) -> bool", Description: "True when the lists share at least one element", Example: "sets.intersects(inputs.labels, ['skip-review', 'wip'])"},
		{Name: "sets.equivalent", Signature: "sets.equivalent(list, list) -> bool", Description: "True when both lists hold the same elements, ignoring order and repeats", Example: "sets.equivalent(inputs.a, inputs.b)"},
		// ext.Math()
		{Name: "math.greatest", Signature: "math.greatest(a, b, ...) | math.greatest(list) -> number", Description: "The largest of the arguments or list elements", Example: "math.greatest(inputs.adds, inputs.dels)"},
		{Name: "math.least", Signature: "math.least(a, b, ...) | math.least(list) -> number", Description: "The smallest of the arguments or list elements", Example: "math.least(inputs.timeouts)"},
		{Name: "math.abs", Signature: "math.abs(number) -> number", Description: "Absolute value (also math.ceil, math.floor, math.round, math.sign)", Example: "math.abs(-3)"},
		// ext.Encoders()
		{Name: "base64.encode", Signature: "base64.encode(bytes) -> string", Description: "Base64-encode bytes", Example: "base64.encode(bytes(inputs.text))"},
		{Name: "base64.decode", Signature: "base64.decode(string) -> bytes", Description: "Decode base64 to bytes; wrap in string() for text", Example: "string(base64.decode(nodes.file.data.content))"},
		// ext.Bindings()
		{Name: "cel.bind", Signature: "cel.bind(name, value, body) -> dyn", Description: "Name an intermediate value once and use it in body", Example: "cel.bind(held, inputs.leases.filter(l, l.state == 'held'), size(held) > 0)"},
		// json
		{Name: "json.decode", Signature: "json.decode(string) -> optional(dyn)", Description: "Parse JSON without failing: optional.none() when the text is empty or not exactly one JSON value. Integers stay integers. Use parseJson when bad input should fail the step", Example: "json.decode(nodes.start.stdout).?status.orValue('error')"},
		// timestamps and durations
		{Name: "timestamp", Signature: "timestamp(string | int) -> timestamp", Description: "Parse an RFC3339 string (or epoch seconds); add a duration, subtract two timestamps for a duration, compare with < >", Example: "timestamp(inputs.expires) > timestamp(now())"},
		{Name: "duration", Signature: "duration(string) -> duration", Description: "Parse a duration such as '45m' or '90s'; timestamp + duration is a timestamp, and .getMinutes()/.getSeconds() read one", Example: "string(timestamp(now()) + duration('45m'))"},
	}
}

// populateCELHelperTypes builds helper type info from proto output message descriptors.
func populateCELHelperTypes() {
	CELHelperTypes = []CELHelperType{
		buildHelperTypeFromProto("MessageOutput", "Standardized output for activities that produce messages",
			"nodes.<id>.message.*", (&reliantv1.MessageOutput{}).ProtoReflect().Descriptor()),
		buildHelperTypeFromProto("ThinkingOutput", "Extended thinking content from LLM (when thinking_level is set)",
			"nodes.<id>.thinking.*", (&reliantv1.ThinkingOutput{}).ProtoReflect().Descriptor()),
		{
			Name:        "ToolCall",
			Description: "Tool invocation request from the LLM",
			AccessPath:  "nodes.<id>.tool_calls[*].*",
			Fields: protoFieldsToCELFields(
				(&reliantv1.ToolCallMsg{}).ProtoReflect().Descriptor()),
		},
		{
			Name:        "ToolResult",
			Description: "Result from executing a tool call",
			AccessPath:  "nodes.<id>.tool_results[*].*",
			Fields: protoFieldsToCELFields(
				(&reliantv1.ToolResultMsg{}).ProtoReflect().Descriptor()),
		},
	}
}

func buildHelperTypeFromProto(name, desc, accessPath string, md protoreflect.MessageDescriptor) CELHelperType {
	return CELHelperType{
		Name:        name,
		Description: desc,
		AccessPath:  accessPath,
		Fields:      protoFieldsToCELFields(md),
	}
}

// protoFieldsToCELFields converts proto message fields to CELField list.
func protoFieldsToCELFields(md protoreflect.MessageDescriptor) []CELField {
	fields := md.Fields()
	result := make([]CELField, 0, fields.Len())
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		// A message_only field is cleared from the activity result before the
		// workflow sees it, so documenting it as CEL-readable would promise a
		// value every template reading it would find absent.
		if wfcel.IsMessageOnly(fd) {
			continue
		}
		result = append(result, CELField{
			Name:        string(fd.Name()),
			Type:        protoKindToSimpleType(fd),
			Description: getProtoFieldComment(fd),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}

// protoKindToSimpleType returns a simple type string for a proto field.
func protoKindToSimpleType(fd protoreflect.FieldDescriptor) string {
	if fd.IsList() {
		return protoKindToSimpleType_inner(fd) + "[]"
	}
	if fd.IsMap() {
		return "object"
	}
	return protoKindToSimpleType_inner(fd)
}

func protoKindToSimpleType_inner(fd protoreflect.FieldDescriptor) string {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "int"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return "double"
	case protoreflect.StringKind:
		return "string"
	case protoreflect.BytesKind:
		return "bytes"
	case protoreflect.EnumKind:
		return "enum"
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return "object"
	default:
		return "unknown"
	}
}

// getProtoFieldComment describes a proto field: its leading comment when the
// descriptor carries source info, else its (reliant) description annotation.
func getProtoFieldComment(fd protoreflect.FieldDescriptor) string {
	// Generated descriptors carry no source info, so in the running binary
	// the annotation is the description that actually reaches get_schema.
	loc := fd.ParentFile().SourceLocations().ByDescriptor(fd)
	if loc.LeadingComments != "" {
		return cleanProtoComment(loc.LeadingComments)
	}
	if opts := fd.Options(); opts != nil {
		if meta, ok := proto.GetExtension(opts, reliantv1.E_Reliant).(*reliantv1.FieldMeta); ok && meta != nil {
			return meta.GetDescription()
		}
	}
	return ""
}

func cleanProtoComment(s string) string {
	s = strings.TrimSpace(s)
	// Remove leading "// " from each line
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(strings.TrimSpace(line), "// ")
	}
	return strings.Join(lines, " ")
}

// =============================================================================
// NODE TYPE POPULATION
// =============================================================================

func populateNodeTypes() {
	// Use TypeRegistry to dynamically discover both args and output descriptors.
	registry := wfcel.NewTypeRegistry()

	// Auto-discover node types from NodeMeta proto annotations on V2Node.args oneof.
	nodeDesc := (&reliantv1.Node{}).ProtoReflect().Descriptor()
	argsOneof := nodeDesc.Oneofs().ByName("args")
	if argsOneof == nil {
		return
	}

	fields := argsOneof.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		msgDesc := fd.Message()
		if msgDesc == nil {
			continue
		}

		// Read NodeMeta from message options.
		opts := msgDesc.Options()
		if opts == nil {
			continue
		}
		ext := proto.GetExtension(opts, reliantv1.E_NodeMeta)
		if ext == nil {
			continue
		}
		meta, ok := ext.(*reliantv1.NodeMeta)
		if !ok || meta == nil || meta.NodeType == "" {
			continue
		}

		info := NodeTypeInfo{
			Name:        meta.DisplayName,
			TypeName:    meta.NodeType,
			Summary:     meta.Description,
			Description: meta.Description,
		}

		// Extract input fields from proto annotations on the args message.
		info.Fields = protoFieldsToNodeFields(msgDesc)

		// Extract output fields dynamically from the TypeRegistry.
		if outputDesc, exists := registry.OutputForNodeType(meta.NodeType); exists {
			info.OutputFields = protoFieldsToNodeFields(outputDesc)
		}

		nodeTypes[meta.NodeType] = info
	}
}

// protoFieldsToNodeFields converts proto message fields to NodeFieldInfo using wfcel.ExtractFieldInfo.
func protoFieldsToNodeFields(md protoreflect.MessageDescriptor) []NodeFieldInfo {
	celFields := wfcel.ExtractFieldInfo(md)
	var result []NodeFieldInfo
	for _, f := range celFields {
		if f.Hidden {
			continue
		}
		result = append(result, NodeFieldInfo{
			Name:        f.Name,
			Type:        f.Type,
			Required:    !f.IsRepeated && f.DefaultValue == "",
			Description: f.Description,
			EnumValues:  f.EnumValues,
			Example:     f.Example,
			TypeHint:    f.TypeHint,
		})
	}
	return result
}

// =============================================================================
// INPUT TYPE POPULATION
// =============================================================================

func populateInputTypes() {
	// Input types map: type name -> description + representative config message
	inputDefs := []struct {
		typeName    string
		displayName string
		description string
		configMsg   protoreflect.MessageDescriptor
	}{
		{"string", "StringInput", "Text string input with optional validation",
			(&reliantv1.StringInputConfig{}).ProtoReflect().Descriptor()},
		{"number", "NumberInput", "Decimal number input with optional min/max",
			(&reliantv1.NumberInputConfig{}).ProtoReflect().Descriptor()},
		{"integer", "IntegerInput", "Whole number input with optional min/max",
			(&reliantv1.IntegerInputConfig{}).ProtoReflect().Descriptor()},
		{"boolean", "BooleanInput", "Boolean toggle input",
			(&reliantv1.BooleanInputConfig{}).ProtoReflect().Descriptor()},
		{"enum", "EnumInput", "Dropdown with predefined values",
			(&reliantv1.EnumInputConfig{}).ProtoReflect().Descriptor()},
		{"model", "ModelInput", "Model selector dropdown",
			(&reliantv1.ModelInputConfig{}).ProtoReflect().Descriptor()},
		{"message", "MessageInput", "Primary user message/prompt input",
			(&reliantv1.MessageInputConfig{}).ProtoReflect().Descriptor()},
		{"attachments", "AttachmentsInput", "File attachment input",
			(&reliantv1.AttachmentsInputConfig{}).ProtoReflect().Descriptor()},
		{"tools", "ToolsInput", "Tool selector input",
			(&reliantv1.ToolsInputConfig{}).ProtoReflect().Descriptor()},
		{"array", "ArrayInput", "Generic array input",
			(&reliantv1.ArrayInputConfig{}).ProtoReflect().Descriptor()},
		{"object", "ObjectInput", "Structured object with JSON Schema validation",
			(&reliantv1.ObjectInputConfig{}).ProtoReflect().Descriptor()},
		{"any", "AnyInput", "Generic input accepting any JSON value",
			(&reliantv1.AnyInputConfig{}).ProtoReflect().Descriptor()},
		{"group", "GroupInput", "Input group for organizing related inputs with preset matching",
			(&reliantv1.GroupInputConfig{}).ProtoReflect().Descriptor()},
		{"preset", "PresetInput", "Dynamic preset picker filtered by tags",
			(&reliantv1.PresetInputConfig{}).ProtoReflect().Descriptor()},
		{IntegrationInputTypeName, "IntegrationInput", "Value an integration defines, written type: <integration>.<type> (for example github.repository); multi makes it a list",
			(&reliantv1.IntegrationInputConfig{}).ProtoReflect().Descriptor()},
	}

	for _, def := range inputDefs {
		info := InputTypeInfo{
			Name:        def.displayName,
			TypeName:    def.typeName,
			Summary:     def.description,
			Description: def.description,
		}

		// Extract fields from InputBase + config-specific fields
		if def.configMsg != nil {
			info.Fields = protoFieldsToInputFields(def.configMsg)
		}

		inputTypes[def.typeName] = info
	}
}

func protoFieldsToInputFields(md protoreflect.MessageDescriptor) []InputFieldInfo {
	fields := md.Fields()
	var result []InputFieldInfo
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)

		// Expand InputBase inline
		if fd.Kind() == protoreflect.MessageKind && fd.Message().FullName() == "reliant.v1.InputBase" {
			baseFields := fd.Message().Fields()
			for j := 0; j < baseFields.Len(); j++ {
				bf := baseFields.Get(j)
				result = append(result, InputFieldInfo{
					Name:        string(bf.Name()),
					Type:        protoKindToSimpleType(bf),
					Description: getProtoFieldComment(bf),
				})
			}
			continue
		}

		result = append(result, InputFieldInfo{
			Name:        string(fd.Name()),
			Type:        protoKindToSimpleType(fd),
			Description: getProtoFieldComment(fd),
		})
	}
	return result
}

// =============================================================================
// SHARED TYPE POPULATION
// =============================================================================

func populateSharedTypes() {
	sharedDefs := []struct {
		name string
		desc string
		msg  protoreflect.MessageDescriptor
	}{
		{"ThreadConfig", "Thread configuration for node execution",
			(&reliantv1.ThreadConfig{}).ProtoReflect().Descriptor()},
		{"InjectConfig", "Message injection into a thread",
			(&reliantv1.InjectConfig{}).ProtoReflect().Descriptor()},
		{"SaveMessageConfig", "Automatic message saving after node completion",
			(&reliantv1.SaveMessageConfig{}).ProtoReflect().Descriptor()},
		{"ProjectConfig", "Project path override for sub-workflows",
			(&reliantv1.ProjectConfig{}).ProtoReflect().Descriptor()},
		{"ResponseTool", "Custom tool for structured LLM output",
			(&reliantv1.ResponseTool{}).ProtoReflect().Descriptor()},
		{"SubWorkflow", "Sub-workflow invocation configuration",
			(&reliantv1.SubWorkflowArgs{}).ProtoReflect().Descriptor()},
		{"ModelSelector", "Model selector using tags or explicit ID",
			(&reliantv1.ModelSelector{}).ProtoReflect().Descriptor()},
		// Output types as shared types (for CEL access documentation)
		{"MessageOutput", "Standardized output for activities that produce messages",
			(&reliantv1.MessageOutput{}).ProtoReflect().Descriptor()},
		{"ThinkingOutput", "Extended thinking content from LLM",
			(&reliantv1.ThinkingOutput{}).ProtoReflect().Descriptor()},
		{"CallLLMOutput", "Output from LLM inference calls",
			(&reliantv1.CallLLMOutput{}).ProtoReflect().Descriptor()},
		{"ExecuteToolsOutput", "Output from tool execution",
			(&reliantv1.ExecuteToolsOutput{}).ProtoReflect().Descriptor()},
		{"RunOutput", "Output from shell command execution",
			(&reliantv1.RunOutput{}).ProtoReflect().Descriptor()},
		{"WorkflowOutput", "Output from sub-workflow execution",
			(&reliantv1.WorkflowOutput{}).ProtoReflect().Descriptor()},
		{"LoopOutput", "Output from loop execution",
			(&reliantv1.LoopOutput{}).ProtoReflect().Descriptor()},
		{"JoinOutput", "Output from join node",
			(&reliantv1.JoinOutput{}).ProtoReflect().Descriptor()},
		{"ApprovalOutput", "Output from approval requests",
			(&reliantv1.ApprovalOutput{}).ProtoReflect().Descriptor()},
		{"SaveMessageOutput", "Output from saving messages to thread",
			(&reliantv1.SaveMessageOutput{}).ProtoReflect().Descriptor()},
		{"CompactOutput", "Output from thread compaction",
			(&reliantv1.CompactOutput{}).ProtoReflect().Descriptor()},
		{"CreateWorktreeOutput", "Output from creating git worktrees",
			(&reliantv1.CreateWorktreeOutput{}).ProtoReflect().Descriptor()},
		{"DeleteWorktreeOutput", "Output from deleting git worktrees",
			(&reliantv1.DeleteWorktreeOutput{}).ProtoReflect().Descriptor()},
		{"SkippedOutput", "Output for nodes skipped due to conditions",
			(&reliantv1.SkippedOutput{}).ProtoReflect().Descriptor()},
		// Top-level structural types. get_schema advertises these by name, so
		// they must resolve here or its own examples fail.
		{"Workflow", "Top-level workflow definition: nodes, edges, inputs, and outputs",
			(&reliantv1.Workflow{}).ProtoReflect().Descriptor()},
		{"Edge", "Connects a source node to destination(s) with conditional routing",
			(&reliantv1.Edge{}).ProtoReflect().Descriptor()},
		{"EdgeCase", "One conditional routing path from an edge",
			(&reliantv1.EdgeCase{}).ProtoReflect().Descriptor()},
	}

	for _, def := range sharedDefs {
		info := SharedTypeInfo{
			Name:        def.name,
			Summary:     def.desc,
			Description: def.desc,
		}

		if def.msg != nil {
			info.Fields = protoFieldsToSharedFields(def.msg)
		}

		sharedTypes[def.name] = info
	}
}

func protoFieldsToSharedFields(md protoreflect.MessageDescriptor) []SharedFieldInfo {
	celFields := wfcel.ExtractFieldInfo(md)
	var result []SharedFieldInfo
	for _, f := range celFields {
		if f.Hidden {
			continue
		}
		result = append(result, SharedFieldInfo{
			Name:        f.Name,
			Type:        f.Type,
			Description: f.Description,
		})
	}
	return result
}
