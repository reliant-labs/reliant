package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/templates"
)

// MCPToolsGenPath is the scaffold-once tool registry on the legacy layout.
//
// Deprecated: the registry follows the project's middleware package; use
// [MCPToolsPath], which takes the resolved layout.
const MCPToolsGenPath = "pkg/middleware/mcp_tools.go"

// MCPToolsPath declares the scaffold-once tool registry, relative to the
// project root and slash-separated: mcp_tools.go in the project's middleware
// package. Each service's derived tools are in its [MCPToolsServicePathFor]
// file.
func MCPToolsPath(l config.GoLayout) string {
	return filepath.ToSlash(l.MiddlewareFile("mcp_tools.go"))
}

// MCPSchemaDoc is protoc-gen-connect-openapi's `format=jsonschema` document:
// one JSON Schema (draft 2020-12) per message, enum and well-known type the
// projected protos reach, under $defs keyed by fully-qualified name, each
// referencing the others as "#/$defs/<name>".
type MCPSchemaDoc struct {
	Defs map[string]json.RawMessage `json:"$defs"`
}

// ParseMCPSchemaDoc decodes the plugin's jsonschema document.
func ParseMCPSchemaDoc(b []byte) (MCPSchemaDoc, error) {
	var d MCPSchemaDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return d, fmt.Errorf("parse jsonschema document: %w", err)
	}
	return d, nil
}

const mcpDefsRef = "#/$defs/"

// Bundle returns the schema of message fq as a self-contained JSON Schema:
// the message's own schema at the root, with every definition it reaches
// (transitively, itself included when it recurses) under the root's own
// $defs, so the plugin's "#/$defs/<name>" references resolve inside it.
// The root must be an object schema, as MCP requires of a tool's input and
// output. The output is compact JSON with sorted keys, so a regenerate is
// byte-identical.
func (d MCPSchemaDoc) Bundle(fq string) (json.RawMessage, error) {
	decode := func(name string) (map[string]any, error) {
		raw, ok := d.Defs[name]
		if !ok {
			return nil, fmt.Errorf("jsonschema document has no definition of %s", name)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v map[string]any
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("decode the jsonschema definition of %s: %w", name, err)
		}
		return v, nil
	}
	root, err := decode(fq)
	if err != nil {
		return nil, err
	}
	if root["type"] != "object" {
		return nil, fmt.Errorf("%s projects to a JSON Schema of type %v, but an MCP tool schema must be an object", fq, root["type"])
	}
	defs := map[string]any{}
	queue := mcpRefs(root, nil)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, done := defs[name]; done {
			continue
		}
		def, err := decode(name)
		if err != nil {
			return nil, err
		}
		defs[name] = def
		queue = mcpRefs(def, queue)
	}
	if len(defs) > 0 {
		root["$defs"] = defs
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSpace(buf.Bytes())), nil
}

// mcpRefs appends the definition names every "#/$defs/<name>" $ref under v
// names. A reference anywhere else (another file) is not followed; the
// plugin writes none.
func mcpRefs(v any, out []string) []string {
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok && strings.HasPrefix(ref, mcpDefsRef) {
			out = append(out, strings.TrimPrefix(ref, mcpDefsRef))
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = mcpRefs(t[k], out)
		}
	case []any:
		for _, e := range t {
			out = mcpRefs(e, out)
		}
	}
	return out
}

// mcpToolEntry is one rendered row of the tool table; the string fields are
// Go expressions.
type mcpToolEntry struct {
	Name, Const, Description, InputSchema, OutputSchema string
	ReadOnly, Destructive, Idempotent, Public           bool
}

// mcpServiceTemplateData drives middleware-mcp-tools-service.go.tmpl: one
// service's tools, behind the one connect import they all name.
type mcpServiceTemplateData struct {
	Service   string
	ProtoFile string
	Import    OpenProcedureImport
	Tools     []mcpToolEntry
}

// MCPToolsServicePathFor is the generated file holding one service's MCP
// tools, relative to the project root and slash-separated:
// mcp_tools_<service>_gen.go in the project's middleware package, named as its
// tools are (the service name in snake case, `Service` dropped).
// RenderMCPToolsFor rejects distinct services that map to the same file.
func MCPToolsServicePathFor(l config.GoLayout, svc ServiceDef) string {
	return filepath.ToSlash(l.MiddlewareFile("mcp_tools_" + naming.ToSnakeCase(strings.TrimSuffix(svc.GenName(), "Service")) + "_gen.go"))
}

// MCPToolsServicePath is [MCPToolsServicePathFor] on the legacy layout.
//
// Deprecated: use [MCPToolsServicePathFor] with the project's layout.
func MCPToolsServicePath(svc ServiceDef) string {
	return MCPToolsServicePathFor(config.LegacyGoLayout(), svc)
}

// RenderMCPTools is [RenderMCPToolsFor] on the legacy layout.
//
// Deprecated: use [RenderMCPToolsFor] with the project's layout.
func RenderMCPTools(tools []MCPToolDef, doc MCPSchemaDoc, modulePath string) (map[string][]byte, error) {
	return RenderMCPToolsFor(config.LegacyGoLayout(), tools, doc, modulePath)
}

// RenderMCPToolsFor renders the MCP tool table from the tools MCPTools decided
// and the plugin's schema document, as files keyed by slash-separated path
// relative to the project root, in the middleware package l names.
//
// The table is a tree, not one file, so it keeps forge's merge invariant:
// MCPToolsPath(l) is scaffold-once registry glue exposing MCPTools() and
// naming no service. Each service's tools are their own MCPToolsServicePathFor
// file, appended to the private registry at package init. Services that opt in, change or leave on two
// branches touch different files, and a file holds exactly one connect
// import, so two services whose Go packages share a name never collide on
// an alias. No tools renders the empty table alone: the scaffolded
// providers.go references MCPTools whether or not the project serves any,
// so a project that opts in later gets /mcp.
func RenderMCPToolsFor(l config.GoLayout, tools []MCPToolDef, doc MCPSchemaDoc, modulePath string) (map[string][]byte, error) {
	files := map[string][]byte{}
	registry := MCPToolsPath(l)
	anchor, err := renderMCPGoFile("middleware-mcp-tools.go.tmpl", registry, nil)
	if err != nil {
		return nil, err
	}
	files[registry] = anchor

	var order []string
	byFile := map[string]*mcpServiceTemplateData{}
	serviceByFile := map[string]string{}
	for _, tl := range tools {
		rel := MCPToolsServicePathFor(l, tl.Service)
		identity := tl.Service.Package + "." + tl.Service.Name
		if previous, ok := serviceByFile[rel]; ok && previous != identity {
			return nil, fmt.Errorf("MCP services %s and %s map to the same generated file %s", previous, identity, rel)
		}
		serviceByFile[rel] = identity
		data, ok := byFile[rel]
		if !ok {
			alias, path := connectPackageFor(tl.Service, modulePath)
			if path == "" {
				return nil, fmt.Errorf("MCP tool %s: cannot resolve the connect package of %s", tl.Name, tl.Service.Name)
			}
			data = &mcpServiceTemplateData{
				Service:   tl.Service.Name,
				ProtoFile: tl.Service.ProtoFile,
				Import:    OpenProcedureImport{Alias: alias, Path: path},
			}
			byFile[rel] = data
			order = append(order, rel)
		}
		in, err := doc.Bundle(mcpTypeFQ(tl.Service, tl.Method.InputTypeFQ, tl.Method.InputType))
		if err != nil {
			return nil, fmt.Errorf("MCP tool %s input schema: %w", tl.Name, err)
		}
		out, err := doc.Bundle(mcpTypeFQ(tl.Service, tl.Method.OutputTypeFQ, tl.Method.OutputType))
		if err != nil {
			return nil, fmt.Errorf("MCP tool %s output schema: %w", tl.Name, err)
		}
		data.Tools = append(data.Tools, mcpToolEntry{
			Name:         tl.Name,
			Const:        data.Import.Alias + "." + naming.ConnectProcedureConst(tl.Service.Name, tl.Method.Name),
			Description:  strconv.Quote(tl.Description),
			InputSchema:  goStringLiteral(string(in)),
			OutputSchema: goStringLiteral(string(out)),
			ReadOnly:     tl.ReadOnly,
			Destructive:  tl.Destructive,
			Idempotent:   tl.Idempotent,
			Public:       tl.Public,
		})
	}
	sort.Strings(order)
	for _, rel := range order {
		b, err := renderMCPGoFile("middleware-mcp-tools-service.go.tmpl", rel, byFile[rel])
		if err != nil {
			return nil, err
		}
		files[rel] = b
	}
	return files, nil
}

func renderMCPGoFile(tmpl, rel string, data any) ([]byte, error) {
	content, err := templates.ProjectTemplates().Render(tmpl, data)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", tmpl, err)
	}
	formatted, err := format.Source(content)
	if err != nil {
		return nil, fmt.Errorf("format %s: %w", rel, err)
	}
	return formatted, nil
}

// mcpTypeFQ is a method message's fully-qualified name, from a descriptor
// older than InputTypeFQ/OutputTypeFQ by the service's package.
func mcpTypeFQ(svc ServiceDef, fq, short string) string {
	if fq != "" {
		return fq
	}
	return svc.Package + "." + short
}
