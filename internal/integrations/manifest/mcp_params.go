package manifest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

// An mcp.tools.<tool>.params entry rewrites one property of a tool's input
// for agents (McpParamOverride). from_attachment, the only source, replaces
// a property that carries a file's encoded bytes with the id of a chat
// attachment: the loader rewrites the derived action's params (see
// rewriteMcpParams), and the go:mcp executor reads the attachment and puts
// its bytes back where the vendor expects them.
const (
	// McpAttachmentDefaultParam is the agent-facing property an unset
	// from_attachment.param means.
	McpAttachmentDefaultParam = "attachment_id"

	// McpAttachmentDefaultMaxBytes is what an unset from_attachment.max_bytes
	// means, and the most it may be: 25 MiB, Gmail's cap on a message's
	// attachments.
	McpAttachmentDefaultMaxBytes = 25 << 20

	// The encodings of a from_attachment vendor property: RFC 4648 base64,
	// standard alphabet and padded (JSON Schema's format: byte), or its URL
	// alphabet.
	McpEncodingBase64    = "base64"
	McpEncodingBase64URL = "base64url"
)

// McpEncodings are the values from_attachment.encoding may take, the first
// being the default an empty value means.
var McpEncodings = []string{McpEncodingBase64, McpEncodingBase64URL}

// McpParamNamePattern is what a from_attachment param must match: a name an
// LLM provider accepts as a property.
var McpParamNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// McpAttachmentParamName is the agent-facing property of p: its param, else
// McpAttachmentDefaultParam.
func McpAttachmentParamName(p *reliantv1.McpAttachmentParam) string {
	return firstNonEmpty(p.GetParam(), McpAttachmentDefaultParam)
}

// McpAttachmentMaxBytes caps one attachment of p, before encoding: its
// max_bytes, else McpAttachmentDefaultMaxBytes.
func McpAttachmentMaxBytes(p *reliantv1.McpAttachmentParam) int64 {
	if n := p.GetMaxBytes(); n > 0 {
		return n
	}
	return McpAttachmentDefaultMaxBytes
}

// McpAttachmentEncoding is how p's vendor property carries the bytes: its
// encoding, else McpEncodingBase64.
func McpAttachmentEncoding(p *reliantv1.McpAttachmentParam) string {
	return firstNonEmpty(p.GetEncoding(), McpEncodingBase64)
}

// McpParamStep is one step of an mcp.tools.<tool>.params path: a property
// name, and whether the path then steps into that property's array items.
type McpParamStep struct {
	Name  string
	Items bool
}

// ParseMcpParamPath parses a param override's key: property names joined by
// ".", where a name followed by "[]" steps into that array's items
// ("attachments[].content" is attachments, its items, then content). The last
// step names the property overridden and never steps into items.
func ParseMcpParamPath(path string) ([]McpParamStep, error) {
	if path == "" {
		return nil, fmt.Errorf("param path is empty")
	}
	parts := strings.Split(path, ".")
	steps := make([]McpParamStep, 0, len(parts))
	for i, p := range parts {
		s := McpParamStep{Name: p}
		if name, ok := strings.CutSuffix(p, "[]"); ok {
			s = McpParamStep{Name: name, Items: true}
		}
		switch {
		case s.Name == "":
			return nil, fmt.Errorf("param path %q: empty property name", path)
		case strings.ContainsAny(s.Name, "[]"):
			return nil, fmt.Errorf("param path %q: %q is not a property name (\"[]\" only ends one)", path, p)
		case s.Items && i == len(parts)-1:
			return nil, fmt.Errorf("param path %q must end at a property, not an array's items", path)
		}
		steps = append(steps, s)
	}
	return steps, nil
}

// McpAttachmentParamPaths lists, sorted, where action a of m takes attachment
// ids as an agent sees its params: each from_attachment override's path with
// its last name replaced by the agent-facing param ("attachments[].content"
// becomes "attachments[].attachment_id"). None for an action that is not
// derived from an MCP tool or takes no attachment.
func McpAttachmentParamPaths(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) []string {
	if a.GetMcpTool() == "" {
		return nil
	}
	params := m.GetMcp().GetTools()[a.GetMcpTool()].GetParams()
	var paths []string
	for _, path := range slices.Sorted(maps.Keys(params)) {
		fa := params[path].GetFromAttachment()
		if fa == nil {
			continue
		}
		param := McpAttachmentParamName(fa)
		if i := strings.LastIndex(path, "."); i >= 0 {
			paths = append(paths, path[:i+1]+param)
		} else {
			paths = append(paths, param)
		}
	}
	return paths
}

// mcpInputSchema is the derived action's copy of t's input schema: its refs
// inlined (inlineSchemaRefs), or an empty object schema when it has none.
// The snapshot is never modified, so a rewrite may edit the copy in place.
func mcpInputSchema(t *reliantv1.McpToolSnapshot) *structpb.Struct {
	if s := t.GetInputSchema(); s != nil {
		return inlineSchemaRefs(s)
	}
	return &structpb.Struct{Fields: map[string]*structpb.Value{"type": structpb.NewStringValue("object")}}
}

// rewriteMcpParams applies a tool's param overrides to schema, the tool's
// inlined input schema (mcpInputSchema), in place, and returns order, the
// top-level property order, with each top-level vendor property replaced by
// its param. Overrides apply in path order, each to the schema the ones
// before it left, so two that would add the same property collide. Every
// rule of an override is checked here, which makes this validateMcpBlock's
// check too; tool names the mcp.tools entry the errors cite.
func rewriteMcpParams(tool string, schema *structpb.Struct, params map[string]*reliantv1.McpParamOverride, order []string) ([]string, error) {
	order = slices.Clone(order)
	for _, path := range slices.Sorted(maps.Keys(params)) {
		where := fmt.Sprintf("mcp.tools.%s.params.%s", tool, path)
		steps, err := ParseMcpParamPath(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		parent, err := mcpParamParent(schema, steps)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		fa := params[path].GetFromAttachment()
		if fa == nil {
			return nil, fmt.Errorf("%s: set a source: from_attachment", where)
		}
		vendor := steps[len(steps)-1].Name
		top := len(steps) == 1
		if err := checkAttachmentParam(where, parent, mcpParamLocation(steps[:len(steps)-1]), vendor, fa, top); err != nil {
			return nil, err
		}
		param := McpAttachmentParamName(fa)
		replaceWithAttachmentParam(parent, vendor, param, fa)
		if i := slices.Index(order, vendor); top && i >= 0 {
			order[i] = param
			if p := fa.GetPathParam(); p != "" {
				order = slices.Insert(order, i+1, p)
			}
		}
	}
	return order, nil
}

// mcpParamParent walks steps through schema's properties, stepping into a
// property's array items where a step says so, and returns the object
// schema whose properties hold the last step's property.
func mcpParamParent(schema *structpb.Struct, steps []McpParamStep) (*structpb.Struct, error) {
	cur := schema
	for i, s := range steps {
		at := mcpParamLocation(steps[:i])
		switch t := schemaType(cur); {
		case t == "array" && i > 0:
			return nil, fmt.Errorf("%s is not an object (write %s[] to step into its items)", at, at)
		case t != "" && t != "object":
			return nil, fmt.Errorf("%s is not an object", at)
		}
		prop := cur.GetFields()["properties"].GetStructValue().GetFields()[s.Name].GetStructValue()
		if prop == nil {
			return nil, fmt.Errorf("no property %q in %s", s.Name, at)
		}
		if i == len(steps)-1 {
			return cur, nil
		}
		if !s.Items {
			cur = prop
			continue
		}
		if t := schemaType(prop); t != "array" {
			return nil, fmt.Errorf("%s is not an array, so it has no items to step into", mcpParamLocation(append(steps[:i:i], McpParamStep{Name: s.Name})))
		}
		if cur = prop.GetFields()["items"].GetStructValue(); cur == nil {
			return nil, fmt.Errorf("%s has no items schema", mcpParamLocation(steps[:i+1]))
		}
	}
	return nil, fmt.Errorf("param path is empty") // unreachable: ParseMcpParamPath returns a step
}

// mcpParamLocation names the schema the steps lead to, for errors:
// "attachments[]", or "the input schema" for none.
func mcpParamLocation(steps []McpParamStep) string {
	if len(steps) == 0 {
		return "the input schema"
	}
	parts := make([]string, len(steps))
	for i, s := range steps {
		parts[i] = s.Name
		if s.Items {
			parts[i] += "[]"
		}
	}
	return strings.Join(parts, ".")
}

// schemaType is a schema's type when it is one name ("" when unset or a
// list of types).
func schemaType(s *structpb.Struct) string {
	return s.GetFields()["type"].GetStringValue()
}

// checkAttachmentParam holds a from_attachment override of vendor, a
// property of parent (at names parent), to its rules: the vendor property
// is a string, param is a free property name, the filename and mime_type
// siblings are string properties, and encoding and max_bytes are in range.
func checkAttachmentParam(where string, parent *structpb.Struct, at, vendor string, fa *reliantv1.McpAttachmentParam, top bool) error {
	props := parent.GetFields()["properties"].GetStructValue().GetFields()
	if t := schemaType(props[vendor].GetStructValue()); t != "string" {
		return fmt.Errorf("%s: from_attachment replaces encoded bytes, so the property must be type: string, not %q", where, t)
	}
	where += ".from_attachment"
	param := McpAttachmentParamName(fa)
	switch {
	case !McpParamNamePattern.MatchString(param):
		return fmt.Errorf("%s: param %q must match %s", where, param, McpParamNamePattern)
	case param != vendor && props[param] != nil:
		return fmt.Errorf("%s: param %q is already a property in %s", where, param, at)
	case top && param == connectionParam:
		return fmt.Errorf("%s: param %q: Reliant reserves it for the saved connection", where, param)
	}
	if pp := fa.GetPathParam(); pp != "" {
		switch {
		case !McpParamNamePattern.MatchString(pp):
			return fmt.Errorf("%s: path_param %q must match %s", where, pp, McpParamNamePattern)
		case pp == param:
			return fmt.Errorf("%s: path_param %q is also the param; name the two differently", where, pp)
		case pp == vendor || props[pp] != nil:
			return fmt.Errorf("%s: path_param %q is already a property in %s", where, pp, at)
		case top && pp == connectionParam:
			return fmt.Errorf("%s: path_param %q: Reliant reserves it for the saved connection", where, pp)
		}
	}
	for _, f := range []struct{ field, name string }{{"filename", fa.GetFilename()}, {"mime_type", fa.GetMimeType()}} {
		switch {
		case f.name == "":
		case f.name == vendor:
			return fmt.Errorf("%s: %s %q is the property this override replaces", where, f.field, f.name)
		case props[f.name] == nil:
			return fmt.Errorf("%s: %s %q is not a property in %s", where, f.field, f.name, at)
		case schemaType(props[f.name].GetStructValue()) != "string":
			return fmt.Errorf("%s: %s %q must name a string property", where, f.field, f.name)
		}
	}
	if err := checkOneOf(where+".encoding", fa.GetEncoding(), McpEncodings); err != nil {
		return err
	}
	if n := fa.GetMaxBytes(); n < 0 || n > McpAttachmentDefaultMaxBytes {
		return fmt.Errorf("%s: max_bytes must be 0..%d (0 means %d)", where, McpAttachmentDefaultMaxBytes, McpAttachmentDefaultMaxBytes)
	}
	return nil
}

// replaceWithAttachmentParam swaps parent's vendor property for param, a
// string that names a chat attachment, required where vendor was. With a
// path_param, that string property is added beside it and the agent passes
// one of the two, so the vendor property leaves required instead: neither is
// required on its own (the executor refuses a call that sets both).
func replaceWithAttachmentParam(parent *structpb.Struct, vendor, param string, fa *reliantv1.McpAttachmentParam) {
	props := parent.GetFields()["properties"].GetStructValue()
	delete(props.Fields, vendor)
	props.Fields[param] = structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
		"type":        structpb.NewStringValue("string"),
		"description": structpb.NewStringValue(attachmentParamDescription(vendor, fa)),
	}})
	pathParam := fa.GetPathParam()
	if pathParam != "" {
		props.Fields[pathParam] = structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
			"type":        structpb.NewStringValue("string"),
			"description": structpb.NewStringValue(pathParamDescription(vendor, param, fa)),
		}})
	}
	required := parent.GetFields()["required"].GetListValue()
	if required == nil {
		return
	}
	kept := required.GetValues()[:0]
	for _, v := range required.GetValues() {
		if v.GetStringValue() == vendor {
			if pathParam != "" {
				continue
			}
			v.Kind = &structpb.Value_StringValue{StringValue: param}
		}
		kept = append(kept, v)
	}
	required.Values = kept
	if len(kept) == 0 {
		// An empty required list is valid JSON Schema, but some providers'
		// tool schemas refuse it.
		delete(parent.Fields, "required")
	}
}

// attachmentParamDescription tells the agent what an attachment param
// takes, and that the bytes never pass through it.
func attachmentParamDescription(vendor string, fa *reliantv1.McpAttachmentParam) string {
	d := fmt.Sprintf("Id of a chat attachment (the user's upload; a file on the machine, via attach_file; or one from attachment.get, generate_image, …). Reliant reads its bytes and sends them as `%s`; never paste file contents here.", vendor)
	if pp := fa.GetPathParam(); pp != "" {
		d += fmt.Sprintf(" Pass this or `%s`, not both.", pp)
	}
	return d + attachmentFillsDescription(fa)
}

// pathParamDescription tells the agent what a path param takes: a file on
// the chat's machine, read server-side like an attachment.
func pathParamDescription(vendor, param string, fa *reliantv1.McpAttachmentParam) string {
	d := fmt.Sprintf("Path of a file on this chat's machine: absolute, or relative to the chat's workspace. "+
		"Reliant reads the file and sends its bytes as `%s`; never paste file contents here. Pass this or `%s`, not both.", vendor, param)
	return d + attachmentFillsDescription(fa)
}

// attachmentFillsDescription names the sibling properties an attachment or
// file fills when the agent leaves them empty, or "" when there are none.
func attachmentFillsDescription(fa *reliantv1.McpAttachmentParam) string {
	var fills []string
	for _, n := range []string{fa.GetFilename(), fa.GetMimeType()} {
		if n != "" {
			fills = append(fills, "`"+n+"`")
		}
	}
	switch len(fills) {
	case 1:
		return " " + fills[0] + " defaults to the attachment's or file's own."
	case 2:
		return " " + fills[0] + " and " + fills[1] + " default to the attachment's or file's own."
	}
	return ""
}
