package manifest

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/tmpl"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"gopkg.in/yaml.v3"
)

// An `mcp:` block backs a curated integration with the vendor's hosted MCP
// server. At load each selected tool of its checked-in snapshot becomes an
// ordinary action (see expandMcp), run by the go:mcp executor and offered to
// agents only (AgentOnly).
const (
	// McpExecutor is the executor of every action that calls an MCP tool.
	McpExecutor = "go:mcp"

	// MaxMcpToolDescription bounds a derived action's description, in
	// characters. Descriptions are never truncated downstream, so a longer
	// vendor description needs a curated override.
	MaxMcpToolDescription = 4096

	// McpIncludeAll, as the only include entry, selects every snapshot tool.
	McpIncludeAll = "*"

	McpTransportStreamableHTTP = "streamable_http"

	McpElicitationForm = "form"
	McpElicitationNone = "none"

	// Confirmation policies: ActionSpec.confirm and McpToolOverride.confirm
	// take never or always; McpBackend.confirm also takes mutating.
	ConfirmNever    = "never"
	ConfirmMutating = "mutating"
	ConfirmAlways   = "always"

	// McpDefaultTimeoutSeconds and McpDefaultMaxResponseBytes are what an
	// unset timeout_seconds or max_response_bytes means.
	McpDefaultTimeoutSeconds   = 60
	McpDefaultMaxResponseBytes = 4 << 20
)

// The values each enum-like field of an mcp block may take, the first being
// the default an empty value means.
var (
	McpTransports   = []string{McpTransportStreamableHTTP}
	McpElicitations = []string{McpElicitationForm, McpElicitationNone}
	McpConfirms     = []string{ConfirmNever, ConfirmMutating, ConfirmAlways}
	ActionConfirms  = []string{ConfirmNever, ConfirmAlways}
)

// mcpIDChar is what a tool name loses on the way to an action id.
var mcpIDChar = regexp.MustCompile(`[^a-z0-9_]`)

// AgentOnly reports whether a is an action the loader derived from m's mcp
// block. Such an action is an agent tool only: a workflow node may not use
// it. A hand-written go:mcp action is not agent-only. The answer is computed
// from the manifest alone, so it survives a clone or a round trip through
// the wire: the derived ids are exactly the selected tools' ids, and the
// loader refuses a hand-written action that takes one of them.
func AgentOnly(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) bool {
	b := m.GetMcp()
	if b == nil || a.GetExecutor() != McpExecutor || a.GetMcpTool() == "" {
		return false
	}
	for _, t := range selectedMcpTools(b) {
		if t.GetName() == a.GetMcpTool() && mcpActionID(b, t.GetName()) == a.GetId() {
			return true
		}
	}
	return false
}

// McpSnapshotTool returns the snapshot entry for a vendor tool name.
func McpSnapshotTool(m *reliantv1.IntegrationManifest, name string) (*reliantv1.McpToolSnapshot, bool) {
	for _, t := range m.GetMcp().GetSnapshot() {
		if t.GetName() == name {
			return t, true
		}
	}
	return nil, false
}

// selectedMcpTools is include (or every snapshot tool, for "*") less
// exclude, in include order (snapshot order for "*"). Names missing from the
// snapshot are skipped; validateMcpBlock refuses them.
func selectedMcpTools(b *reliantv1.McpBackend) []*reliantv1.McpToolSnapshot {
	byName := map[string]*reliantv1.McpToolSnapshot{}
	for _, t := range b.GetSnapshot() {
		if _, dup := byName[t.GetName()]; !dup {
			byName[t.GetName()] = t
		}
	}
	var names []string
	if slices.Equal(b.GetInclude(), []string{McpIncludeAll}) {
		for _, t := range b.GetSnapshot() {
			names = append(names, t.GetName())
		}
	} else {
		names = b.GetInclude()
	}
	var out []*reliantv1.McpToolSnapshot
	seen := map[string]bool{}
	for _, n := range names {
		t, ok := byName[n]
		if !ok || seen[n] || slices.Contains(b.GetExclude(), n) {
			continue
		}
		seen[n] = true
		out = append(out, t)
	}
	return out
}

// mcpActionID is the action id of a vendor tool: its override's id, else the
// name lower-cased with every character outside [a-z0-9_] turned into "_"
// (search-records → search_records).
func mcpActionID(b *reliantv1.McpBackend, name string) string {
	if id := b.GetTools()[name].GetId(); id != "" {
		return id
	}
	return mcpIDChar.ReplaceAllString(strings.ToLower(name), "_")
}

// expandMcp appends one action per selected snapshot tool to m. It runs
// before Validate, which then holds the derived actions to the ordinary
// rules too. root is the assembled YAML, read for each tool's declared
// property order (a Struct keeps none).
func expandMcp(root *yaml.Node, m *reliantv1.IntegrationManifest, trust Trust) error {
	b := m.GetMcp()
	if b == nil {
		return nil
	}
	if err := validateMcpBlock(b, declaredParams(m.GetConnection()), trust); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, a := range m.GetActions() {
		ids[a.GetId()] = true
	}
	order := snapshotPropertyOrder(root)
	conn := m.GetConnection()
	for _, t := range selectedMcpTools(b) {
		name := t.GetName()
		id := mcpActionID(b, name)
		if !ActionIDPattern.MatchString(id) {
			return fmt.Errorf("mcp tool %q: action id %q must match %s; set mcp.tools.%s.id", name, id, ActionIDPattern, name)
		}
		if ids[id] {
			return fmt.Errorf("mcp tool %q: action id %q is already taken by another action; set mcp.tools.%s.id", name, id, name)
		}
		ids[id] = true
		a, err := mcpAction(m, b, t, id, order[name], needsConnection(conn))
		if err != nil {
			return err
		}
		if tn := ToolName(m, a); !ToolNamePattern.MatchString(tn) {
			return fmt.Errorf("mcp tool %q: tool name %q must match %s (at most 64 characters); set mcp.tools.%s.tool_name", name, tn, ToolNamePattern, name)
		}
		m.Actions = append(m.Actions, a)
	}
	return nil
}

// needsConnection says whether calls take a credential, and so whether a
// derived action offers the connection param.
func needsConnection(conn *reliantv1.ConnectionSpec) bool {
	return len(conn.GetAuth()) > 0 || conn.GetUse() != nil
}

// mcpAction derives the action of snapshot tool t. Its params are t's input
// schema with refs inlined and the tool's param overrides applied, plus the
// connection param.
func mcpAction(m *reliantv1.IntegrationManifest, b *reliantv1.McpBackend, t *reliantv1.McpToolSnapshot, id string, order []string, withConnection bool) (*reliantv1.ActionSpec, error) {
	o := b.GetTools()[t.GetName()]
	mutates := McpToolMutates(b, t)
	a := &reliantv1.ActionSpec{
		Id:          id,
		DisplayName: firstNonEmpty(o.GetDisplayName(), strings.TrimSuffix(strings.TrimSpace(t.GetTitle()), "."), t.GetName()),
		Summary:     firstNonEmpty(o.GetSummary(), firstSentence(t.GetDescription()), strings.TrimSpace(t.GetTitle())),
		Description: firstNonEmpty(o.GetDescription(), t.GetDescription()),
		Keywords:    slices.Clone(o.GetKeywords()),
		Placement:   PlacementServer,
		Executor:    McpExecutor,
		McpTool:     t.GetName(),
		Mutates:     mutates,
		Confirm:     mcpConfirm(b, o, mutates),
		Tool:        &reliantv1.ToolSpec{Expose: true, Name: o.GetToolName(), Tags: slices.Clone(o.GetTags()), Deprecated: o.GetDeprecated()},
	}
	params := mcpInputSchema(t)
	paramOrder, err := rewriteMcpParams(t.GetName(), params, o.GetParams(), order)
	if err != nil {
		return nil, err
	}
	for name, value := range o.GetParamDefaults().GetFields() {
		prop := params.GetFields()["properties"].GetStructValue().GetFields()[name].GetStructValue()
		if prop == nil {
			return nil, fmt.Errorf("mcp.tools.%s.param_defaults: unknown property %q", t.GetName(), name)
		}
		prop.Fields["default"] = proto.Clone(value).(*structpb.Value)
	}
	a.ParamOrder = paramOrder
	if mutates {
		for _, target := range b.GetTargetParams() {
			if params.GetFields()["properties"].GetStructValue().GetFields()[target] != nil {
				a.TargetParams = append(a.TargetParams, target)
			}
		}
	}
	if withConnection {
		props := params.GetFields()["properties"].GetStructValue()
		if props == nil {
			props = &structpb.Struct{Fields: map[string]*structpb.Value{}}
			params.Fields["properties"] = structpb.NewStructValue(props)
		}
		props.Fields[connectionParam] = structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
			"type":        structpb.NewStringValue("string"),
			"description": structpb.NewStringValue(connectionParamDescription(m)),
		}})
		a.ParamOrder = append(a.ParamOrder, connectionParam)
	}
	a.Params = params
	return a, nil
}

// maxSchemaRefDepth bounds how many local $refs inlineSchemaRefs follows one
// inside another. A recursive definition (a node whose children are nodes)
// has no finite inlined form, so expansion cuts it here, and at the first
// repeat of a definition it is already expanding, with a permissive
// {type: object}: the model loses the shape of the deepest level, never the
// ability to send it.
const maxSchemaRefDepth = 8

// inlineSchemaRefs returns a copy of an MCP tool's input schema with every
// local reference ("#/$defs/<name>", or draft-07's "#/definitions/<name>")
// replaced by the definition it names, nested references included, and the
// definitions dropped. LLM providers take a self-contained schema only:
// Anthropic refuses $defs and none of them resolves a $ref. Keys beside a
// $ref (Google puts a description there) override the definition's. A ref
// that names no definition here (dangling, another document, or a pointer
// into something other than a definition) is cut like a recursive one. The
// snapshot is never modified.
func inlineSchemaRefs(s *structpb.Struct) *structpb.Struct {
	root := s.AsMap()
	r := refInliner{defs: map[string]any{}}
	escape := strings.NewReplacer("~", "~0", "/", "~1")
	for _, kw := range []string{"$defs", "definitions"} {
		defs, _ := root[kw].(map[string]any)
		for name, d := range defs {
			r.defs["#/"+kw+"/"+escape.Replace(name)] = d
		}
	}
	out, err := structpb.NewStruct(r.schema(root, nil).(map[string]any))
	if err != nil {
		// Unreachable: AsMap yields only what NewStruct accepts.
		return proto.Clone(s).(*structpb.Struct)
	}
	return out
}

// refInliner holds a schema's definitions, keyed by the ref that names each.
type refInliner struct {
	defs map[string]any
}

// schema returns a copy of the schema v with its refs inlined. stack is the
// refs being expanded around v, outermost first. Only schema positions are
// rewritten; literal data (enum, const, default, examples) is copied as is,
// so a "$ref" key inside a default value is left alone.
func (r refInliner) schema(v any, stack []string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v // a boolean schema
	}
	out := map[string]any{}
	if ref, ok := m["$ref"].(string); ok {
		def, found := r.defs[ref]
		var inlined map[string]any
		if found && len(stack) < maxSchemaRefDepth && !slices.Contains(stack, ref) {
			inlined, _ = r.schema(def, append(slices.Clip(stack), ref)).(map[string]any)
		}
		if inlined == nil {
			inlined = map[string]any{"type": "object"}
		}
		out = inlined
	}
	for k, sv := range m {
		switch k {
		case "$ref", "$defs", "definitions":
			continue
		case "properties", "patternProperties", "dependentSchemas":
			if named, ok := sv.(map[string]any); ok {
				copied := make(map[string]any, len(named))
				for name, p := range named {
					copied[name] = r.schema(p, stack)
				}
				out[k] = copied
				continue
			}
		case "items", "prefixItems", "additionalItems", "unevaluatedItems", "contains",
			"additionalProperties", "unevaluatedProperties", "propertyNames",
			"allOf", "anyOf", "oneOf", "not", "if", "then", "else":
			if list, ok := sv.([]any); ok {
				copied := make([]any, len(list))
				for i, p := range list {
					copied[i] = r.schema(p, stack)
				}
				out[k] = copied
			} else {
				out[k] = r.schema(sv, stack)
			}
			continue
		}
		out[k] = sv
	}
	return out
}

// connectionParam is the action parameter that names a saved connection
// (httpaction.ConnectionParam, which this package cannot import).
const connectionParam = "connection"

func connectionParamDescription(m *reliantv1.IntegrationManifest) string {
	owner := firstNonEmpty(m.GetDisplayName(), m.GetId())
	if u := m.GetConnection().GetUse(); u != nil {
		owner = u.GetIntegration()
	}
	return fmt.Sprintf("Id of a saved %s connection to use. Omit to use your default %s connection.", owner, owner)
}

// McpToolMutates classifies vendor tool t of mcp block b as a write (true)
// or a read, deciding with the first of these that applies:
//
//  1. the tool's override, mcp.tools.<name>.mutates;
//  2. mcp.read_tools: a tool matching one of its names or globs is a read
//     (validateMcpBlock refuses a match on a tool the vendor marks
//     destructive that has no override);
//  3. the vendor's annotations, when mcp.trust_annotations is unset or true:
//     readOnlyHint without destructiveHint is a read;
//  4. otherwise a write. A tool nothing classifies, an unannotated one
//     included, fails closed.
func McpToolMutates(b *reliantv1.McpBackend, t *reliantv1.McpToolSnapshot) bool {
	if o := b.GetTools()[t.GetName()]; o != nil && o.Mutates != nil {
		return o.GetMutates()
	}
	if mcpReadToolMatch(b, t.GetName()) != "" {
		return false
	}
	if McpTrustsAnnotations(b) {
		ann := t.GetAnnotations()
		return !ann.GetReadOnlyHint() || ann.GetDestructiveHint()
	}
	return true
}

// McpTrustsAnnotations reports whether b classifies tools by the vendor's
// annotations: mcp.trust_annotations, true when unset.
func McpTrustsAnnotations(b *reliantv1.McpBackend) bool {
	return b.TrustAnnotations == nil || b.GetTrustAnnotations()
}

// McpDestructive reports whether action a, derived from m's mcp block, calls
// a tool its vendor marks destructive (destructiveHint). It is read whatever
// mcp.trust_annotations says: it only ever adds a warning to a confirmation
// card, never makes a tool a read.
func McpDestructive(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) bool {
	if a.GetMcpTool() == "" {
		return false
	}
	t, ok := McpSnapshotTool(m, a.GetMcpTool())
	return ok && t.GetAnnotations().GetDestructiveHint()
}

// mcpReadToolMatch is the first mcp.read_tools entry that matches the tool
// name (path.Match), or "".
func mcpReadToolMatch(b *reliantv1.McpBackend, name string) string {
	for _, p := range b.GetReadTools() {
		if ok, err := path.Match(p, name); err == nil && ok {
			return p
		}
	}
	return ""
}

// validateMcpReadTools holds mcp.read_tools to what it is for: a reviewed
// list of the tools that only read. Each entry is a valid glob that is not
// "*" and matches a snapshot tool, and none matches a tool the vendor marks
// destructive unless that tool's override decides it.
func validateMcpReadTools(b *reliantv1.McpBackend) error {
	for i, p := range b.GetReadTools() {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("mcp.read_tools[%d] is empty", i)
		}
		if p == McpIncludeAll {
			return fmt.Errorf("mcp.read_tools: %q would make every tool a read; list the tools that only read", p)
		}
		if _, err := path.Match(p, ""); err != nil {
			return fmt.Errorf("mcp.read_tools[%d] %q is not a valid glob: %w", i, p, err)
		}
		matched := false
		for _, t := range b.GetSnapshot() {
			ok, _ := path.Match(p, t.GetName())
			if !ok {
				continue
			}
			matched = true
			if o := b.GetTools()[t.GetName()]; t.GetAnnotations().GetDestructiveHint() && (o == nil || o.Mutates == nil) {
				return fmt.Errorf("mcp.read_tools %q matches %q, which its vendor marks destructive; set mcp.tools.%s.mutates to decide it", p, t.GetName(), t.GetName())
			}
		}
		if !matched {
			return fmt.Errorf("mcp.read_tools %q matches no tool in mcp.snapshot", p)
		}
	}
	return nil
}

// validateDispatchParam holds an override's dispatch_param to a string
// property of the tool's input schema, on a tool that classifies as a write:
// only a call's argument may make it a read (McpCallReads).
func validateDispatchParam(b *reliantv1.McpBackend, t *reliantv1.McpToolSnapshot, o *reliantv1.McpToolOverride) error {
	dp := o.GetDispatchParam()
	if dp == "" {
		return nil
	}
	n := t.GetName()
	prop := t.GetInputSchema().GetFields()["properties"].GetStructValue().GetFields()[dp].GetStructValue()
	if prop == nil {
		return fmt.Errorf("mcp.tools.%s.dispatch_param %q is not a property of the tool's input schema", n, dp)
	}
	if prop.GetFields()["type"].GetStringValue() != "string" {
		return fmt.Errorf("mcp.tools.%s.dispatch_param %q must name a string property", n, dp)
	}
	if !McpToolMutates(b, t) {
		return fmt.Errorf("mcp.tools.%s.dispatch_param: the tool classifies as a read; a dispatcher stays a write at load (only a call's target makes it a read), so drop it from read_tools or set mutates: true", n)
	}
	return nil
}

// McpDispatchTarget is the snapshot tool a call of action a dispatches to,
// for an action derived from m's mcp block whose override sets
// dispatch_param: the tool the argument names. ok is false for any other
// action, and for a missing, non-string or unknown argument.
func McpDispatchTarget(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any) (t *reliantv1.McpToolSnapshot, ok bool) {
	if !AgentOnly(m, a) {
		return nil, false
	}
	dp := m.GetMcp().GetTools()[a.GetMcpTool()].GetDispatchParam()
	if dp == "" {
		return nil, false
	}
	name, isString := params[dp].(string)
	if !isString || name == "" {
		return nil, false
	}
	return McpSnapshotTool(m, name)
}

// IsMcpDispatcher reports whether a is a derived MCP action whose override
// sets dispatch_param.
func IsMcpDispatcher(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) bool {
	return AgentOnly(m, a) && m.GetMcp().GetTools()[a.GetMcpTool()].GetDispatchParam() != ""
}

// McpCallReads reports whether one call of action a, with these arguments,
// only reads: a is a derived MCP action whose override sets dispatch_param
// and not confirm: always, and the argument names a snapshot tool this
// backend classifies as a read. Anything else is false (fail closed).
func McpCallReads(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any) bool {
	t, ok := McpDispatchTarget(m, a, params)
	if !ok {
		return false
	}
	b := m.GetMcp()
	if b.GetTools()[a.GetMcpTool()].GetConfirm() == ConfirmAlways {
		return false
	}
	if b.GetTools()[t.GetName()].GetDispatchParam() != "" {
		return false
	}
	return !McpToolMutates(b, t)
}

// mcpConfirm resolves a derived action's confirmation policy: the tool's
// override, else mcp.confirm, where mutating means always for an action that
// mutates and never otherwise.
func mcpConfirm(b *reliantv1.McpBackend, o *reliantv1.McpToolOverride, mutates bool) string {
	if c := o.GetConfirm(); c != "" {
		return c
	}
	switch b.GetConfirm() {
	case ConfirmAlways:
		return ConfirmAlways
	case ConfirmMutating:
		if mutates {
			return ConfirmAlways
		}
	}
	return ConfirmNever
}

// snapshotPropertyOrder maps each snapshot tool to its input_schema's
// properties in declared order.
func snapshotPropertyOrder(root *yaml.Node) map[string][]string {
	out := map[string][]string{}
	snap := yamlChild(yamlChild(yamlDocument(root), "mcp"), "snapshot")
	if snap == nil || snap.Kind != yaml.SequenceNode {
		return out
	}
	for _, el := range snap.Content {
		name := yamlChild(el, "name")
		props := yamlChild(yamlChild(el, "input_schema"), "properties")
		if name == nil || props == nil || props.Kind != yaml.MappingNode {
			continue
		}
		var keys []string
		for j := 0; j+1 < len(props.Content); j += 2 {
			if key := props.Content[j].Value; key != "<<" {
				keys = append(keys, key)
			}
		}
		out[name.Value] = keys
	}
	return out
}

// firstSentence is the first sentence of a description's first paragraph, on
// one line and at most 200 bytes: what a summary may hold.
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\n\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.Join(strings.Fields(s), " ")
	for i := 0; i < len(s); i++ {
		if s[i] == '.' && (i+1 == len(s) || s[i+1] == ' ') {
			s = s[:i+1]
			break
		}
	}
	return clip(s, 200)
}

// clip shortens s to at most n bytes, at a word boundary where it can, and
// marks the cut with an ellipsis.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const ellipsis = "…"
	cut := n - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if sp := strings.LastIndexByte(s[:cut], ' '); sp > cut/2 {
		cut = sp
	}
	return strings.TrimRight(s[:cut], " ,;:") + ellipsis
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// mcpURLShape checks an mcp.url: https with a literal host, and in its path
// only {{ connection.params.<name> }} of a declared param. It returns the
// url with each template replaced by a placeholder segment, so its host can
// be checked against the connection's.
func mcpURLShape(raw string, params map[string]bool) (*url.URL, error) {
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, fmt.Errorf("%q must be an https URL", raw)
	}
	hostEnd := strings.IndexAny(rest, "/?#")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	if tmpl.HasExpr(rest[:hostEnd]) {
		return nil, fmt.Errorf("%q: only path segments may be templated; the host stays literal", raw)
	}
	tail := rest[hostEnd:]
	if i := strings.IndexAny(tail, "?#"); i >= 0 && tmpl.HasExpr(tail[i:]) {
		return nil, fmt.Errorf("%q: only path segments may be templated, not the query or fragment", raw)
	}
	for _, seg := range templateSegments(tail) {
		name, ok := urlParamName(seg)
		if !ok {
			return nil, fmt.Errorf("only {{ connection.params.<name> }} may be interpolated, not %s", seg)
		}
		if !params[name] {
			return nil, fmt.Errorf("unknown connection param %q: declare it in connection.connection_params", name)
		}
	}
	shape := raw
	for _, seg := range templateSegments(tail) {
		shape = strings.Replace(shape, seg, "x", 1)
	}
	return parseHTTPS(shape)
}

// declaredParams is the set of conn's connection param names.
func declaredParams(conn *reliantv1.ConnectionSpec) map[string]bool {
	out := map[string]bool{}
	for _, p := range conn.GetConnectionParams() {
		out[p.GetName()] = true
	}
	return out
}

// McpURL is b's endpoint for a connection with the given params: mcp.url with
// each {{ connection.params.<name> }} filled in (path-escaped). A literal url
// is returned as is; a templated one needs every param it names.
func McpURL(b *reliantv1.McpBackend, params map[string]string) (string, error) {
	raw := b.GetUrl()
	if !tmpl.HasExpr(raw) {
		return raw, nil
	}
	values := make(map[string]string, len(params))
	for k, v := range params {
		values[ParamVar+k] = v
	}
	u, err := ExpandURL(raw, values)
	if err != nil {
		return "", fmt.Errorf("mcp.url: %w", err)
	}
	return u.String(), nil
}

// validateMcpBlock applies the rules of an mcp block that need nothing
// outside it but the declared connection params: trust, the endpoint's form, enums and bounds, the snapshot,
// the tool names it selects and overrides, and the per-tool rules (reserved
// param, description length, param overrides).
func validateMcpBlock(b *reliantv1.McpBackend, params map[string]bool, trust Trust) error {
	if trust != TrustCurated {
		return fmt.Errorf("mcp may only be declared by curated integrations")
	}
	if _, err := mcpURLShape(b.GetUrl(), params); err != nil {
		return fmt.Errorf("mcp.url: %w", err)
	}
	for _, c := range []struct {
		name, value string
		allowed     []string
	}{
		{"mcp.transport", b.GetTransport(), McpTransports},
		{"mcp.elicitation", b.GetElicitation(), McpElicitations},
		{"mcp.confirm", b.GetConfirm(), McpConfirms},
	} {
		if err := checkOneOf(c.name, c.value, c.allowed); err != nil {
			return err
		}
	}
	if b.GetTimeoutSeconds() < 0 || b.GetTimeoutSeconds() > MaxTimeoutSeconds {
		return fmt.Errorf("mcp.timeout_seconds must be 0..%d (0 means %d)", MaxTimeoutSeconds, McpDefaultTimeoutSeconds)
	}
	if b.GetMaxResponseBytes() < 0 || b.GetMaxResponseBytes() > MaxResponseBytesLimit {
		return fmt.Errorf("mcp.max_response_bytes must be 0..%d (0 means %d)", MaxResponseBytesLimit, McpDefaultMaxResponseBytes)
	}
	if len(b.GetSnapshot()) == 0 {
		return fmt.Errorf("mcp.snapshot is required: `snapshot: {$ref: mcp_tools.yaml}`, written by `task integrations:mcp-snapshot`")
	}
	snap := map[string]*reliantv1.McpToolSnapshot{}
	for i, t := range b.GetSnapshot() {
		if t.GetName() == "" {
			return fmt.Errorf("mcp.snapshot[%d]: name is required", i)
		}
		if snap[t.GetName()] != nil {
			return fmt.Errorf("mcp.snapshot: tool %q is listed twice", t.GetName())
		}
		snap[t.GetName()] = t
	}
	if len(b.GetInclude()) == 0 {
		return fmt.Errorf("mcp.include is required: the tools to expose, or [\"*\"] for every one")
	}
	if err := validateMcpReadTools(b); err != nil {
		return err
	}
	inSnapshot := func(where, name string) error {
		if snap[name] == nil {
			return fmt.Errorf("%s: %q is not a tool in mcp.snapshot", where, name)
		}
		return nil
	}
	if !slices.Equal(b.GetInclude(), []string{McpIncludeAll}) {
		seen := map[string]bool{}
		for _, n := range b.GetInclude() {
			if n == McpIncludeAll {
				return fmt.Errorf("mcp.include: %q must be the only entry", McpIncludeAll)
			}
			if seen[n] {
				return fmt.Errorf("mcp.include: %q is listed twice", n)
			}
			seen[n] = true
			if err := inSnapshot("mcp.include", n); err != nil {
				return err
			}
		}
	}
	for _, n := range b.GetExclude() {
		if err := inSnapshot("mcp.exclude", n); err != nil {
			return err
		}
	}
	for n, o := range b.GetTools() {
		if err := inSnapshot("mcp.tools", n); err != nil {
			return err
		}
		if err := checkOneOf(fmt.Sprintf("mcp.tools.%s.confirm", n), o.GetConfirm(), ActionConfirms); err != nil {
			return err
		}
		if o.GetToolName() != "" && !ToolNamePattern.MatchString(o.GetToolName()) {
			return fmt.Errorf("mcp.tools.%s.tool_name %q must match %s", n, o.GetToolName(), ToolNamePattern)
		}
		if c := utf8.RuneCountInString(o.GetDescription()); c > MaxMcpToolDescription {
			return fmt.Errorf("mcp.tools.%s.description is %d characters; at most %d", n, c, MaxMcpToolDescription)
		}
		if _, err := rewriteMcpParams(n, mcpInputSchema(snap[n]), o.GetParams(), nil); err != nil {
			return err
		}
		if err := validateDispatchParam(b, snap[n], o); err != nil {
			return err
		}
	}
	for _, t := range selectedMcpTools(b) {
		n := t.GetName()
		if _, ok := t.GetInputSchema().GetFields()["properties"].GetStructValue().GetFields()[connectionParam]; ok {
			return fmt.Errorf("mcp tool %q: its input_schema has a %q property, which Reliant reserves for the saved connection; exclude the tool, or wrap it in a hand-written action", n, connectionParam)
		}
		if b.GetTools()[n].GetDescription() == "" {
			if c := utf8.RuneCountInString(t.GetDescription()); c > MaxMcpToolDescription {
				return fmt.Errorf("mcp tool %q: its description is %d characters, over %d; set a curated mcp.tools.%s.description", n, c, MaxMcpToolDescription, n)
			}
		}
	}
	return nil
}

// validateMcp is the mcp block's share of Validate: the block's own rules,
// plus the endpoint host against the connection's hosts.
func validateMcp(m *reliantv1.IntegrationManifest, conn *reliantv1.ConnectionSpec, allowed map[string]bool, trust Trust) error {
	b := m.GetMcp()
	if b == nil {
		return nil
	}
	params := declaredParams(conn)
	if err := validateMcpBlock(b, params, trust); err != nil {
		return err
	}
	// The same SSRF rule as a request's url (checkHost): the credential is
	// pinned to the connection's hosts.
	u, err := mcpURLShape(b.GetUrl(), params)
	if err != nil {
		return fmt.Errorf("mcp.url: %w", err)
	}
	if conn.GetAllowAnyPublicHost() {
		return fmt.Errorf("mcp cannot be combined with connection.allow_any_public_host: the endpoint's host is pinned")
	}
	if !allowed[strings.ToLower(u.Host)] {
		return fmt.Errorf("mcp.url host %q is outside connection.base_url and allowed_hosts", u.Host)
	}
	return nil
}

// validateActionMcp holds an action's mcp_tool to its executor and the
// snapshot, and its confirm policy to where it can run.
func validateActionMcp(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) error {
	if err := checkOneOf("confirm", a.GetConfirm(), ActionConfirms); err != nil {
		return err
	}
	if a.GetConfirm() == ConfirmAlways && a.GetPlacement() == PlacementDaemon {
		return fmt.Errorf("confirm: always needs placement server or any: the confirmation pause runs on the server")
	}
	switch {
	case a.GetExecutor() == McpExecutor && a.GetMcpTool() == "":
		return fmt.Errorf("executor %s needs mcp_tool, the vendor tool it calls", McpExecutor)
	case a.GetMcpTool() != "" && a.GetExecutor() != McpExecutor:
		return fmt.Errorf("mcp_tool needs executor: %s", McpExecutor)
	case a.GetMcpTool() != "":
		if m.GetMcp() == nil {
			return fmt.Errorf("mcp_tool %q needs the manifest's mcp block", a.GetMcpTool())
		}
		if _, ok := McpSnapshotTool(m, a.GetMcpTool()); !ok {
			return fmt.Errorf("mcp_tool %q is not a tool in mcp.snapshot", a.GetMcpTool())
		}
	}
	return nil
}
