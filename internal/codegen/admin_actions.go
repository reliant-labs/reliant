package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/pkg/adminaction"
)

// Admin actions from rpcs (forge skill load api-admin).
//
// An rpc opts in with `(forge.v1.method).admin`; there is no service-wide
// default, so every action is its own decision. AdminActions is the one
// place that decides the declared set: the manifest (gen/forge_admin_actions/,
// one file per service), the admin procedure tables in procedures_gen.go and
// the lint lane all read its answer.

// AdminActionDef is one rpc declaring an admin action.
type AdminActionDef struct {
	// Service is the ServiceDef the rpc belongs to; Method is the rpc,
	// whose Admin is non-nil.
	Service ServiceDef
	Method  Method
}

// ID is the action's id, the rpc's fully-qualified proto name.
func (a AdminActionDef) ID() string {
	return a.Service.Package + "." + a.Service.Name + "." + a.Method.Name
}

// Procedure is the rpc's Connect procedure path.
func (a AdminActionDef) Procedure() string {
	return "/" + a.Service.Package + "." + a.Service.Name + "/" + a.Method.Name
}

// AdminActions decides the admin actions the services declare, sorted by
// id. It refuses (returns an error naming every defect) what cannot be an
// action: a streaming rpc (an operator call is one request and one
// response) and a bulk_max_rows outside 0..adminaction.MaxBulkRows. What
// is merely unwise (no roles, no comment) is lint's to say, warn-first.
func AdminActions(services []ServiceDef) ([]AdminActionDef, error) {
	var actions []AdminActionDef
	var errs []string
	for _, svc := range services {
		for _, m := range svc.Methods {
			if m.Admin == nil {
				continue
			}
			def := AdminActionDef{Service: svc, Method: m}
			where := def.ID()
			if m.ClientStreaming || m.ServerStreaming {
				errs = append(errs, fmt.Sprintf("%s: (forge.v1.method).admin is set on a streaming rpc; an admin action is one request and one response, so remove admin from it or make it unary", where))
				continue
			}
			if n := m.Admin.BulkMaxRows; n < 0 || n > adminaction.MaxBulkRows {
				errs = append(errs, fmt.Sprintf("%s: admin.bulk_max_rows %d is outside 0..%d", where, n, adminaction.MaxBulkRows))
				continue
			}
			actions = append(actions, def)
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, fmt.Errorf("admin actions cannot be generated:\n  %s", strings.Join(errs, "\n  "))
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].ID() < actions[j].ID() })
	return actions, nil
}

// AdminLabel is an rpc name as an action label in sentence case:
// "RefundOrder" → "Refund order", "ResetMFA" → "Reset MFA".
func AdminLabel(rpc string) string {
	words := strings.Fields(naming.Humanize(rpc))
	for i := 1; i < len(words); i++ {
		if !isAllUpper(words[i]) {
			words[i] = strings.ToLower(words[i])
		}
	}
	return strings.Join(words, " ")
}

func isAllUpper(w string) bool {
	letters := 0
	for _, r := range w {
		if unicode.IsLetter(r) {
			letters++
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return letters > 1
}

// BuildAdminManifest projects the actions AdminActions decided onto the
// manifest, with each request and response schema bundled from doc (the
// protoc-gen-connect-openapi jsonschema document the MCP tools use), the
// redacted response properties marked with adminaction.RedactKeyword and
// the row lists with adminaction.RowSubjectKeyword.
func BuildAdminManifest(actions []AdminActionDef, doc MCPSchemaDoc) (adminaction.Manifest, error) {
	m := adminaction.Manifest{Schema: adminaction.ManifestSchema, Actions: []adminaction.Action{}}
	for _, a := range actions {
		in, err := adminBundle(doc, a.Service, mcpTypeFQ(a.Service, a.Method.InputTypeFQ, a.Method.InputType), false)
		if err != nil {
			return m, fmt.Errorf("admin action %s request schema: %w", a.ID(), err)
		}
		out, err := adminBundle(doc, a.Service, mcpTypeFQ(a.Service, a.Method.OutputTypeFQ, a.Method.OutputType), true)
		if err != nil {
			return m, fmt.Errorf("admin action %s response schema: %w", a.ID(), err)
		}
		decl := a.Method.Admin
		label := strings.TrimSpace(decl.Label)
		if label == "" {
			label = AdminLabel(a.Method.Name)
		}
		confirm := adminaction.ConfirmClick
		if decl.Confirm == adminaction.ConfirmTyped || decl.Dangerous {
			confirm = adminaction.ConfirmTyped
		}
		reason := adminaction.ReasonRequired
		if decl.Reason == adminaction.ReasonOptional {
			reason = adminaction.ReasonOptional
		}
		audience := a.Service.Audience
		if audience == "" {
			audience = "user"
		}
		roles := append([]string{}, decl.Roles...)
		m.Actions = append(m.Actions, adminaction.Action{
			ID:             a.ID(),
			Procedure:      a.Procedure(),
			Service:        a.Service.Package + "." + a.Service.Name,
			Method:         a.Method.Name,
			Audience:       audience,
			Label:          label,
			Help:           a.Method.Description,
			Roles:          roles,
			Subject:        decl.Subject,
			Fields:         adminFields(a),
			Confirm:        confirm,
			Reason:         reason,
			Idempotent:     decl.Idempotent,
			Impersonate:    decl.Impersonate,
			Dangerous:      decl.Dangerous,
			UserCallable:   decl.UserCallable,
			DryRun:         decl.DryRun,
			BulkMaxRows:    int(decl.BulkMaxRows),
			Mutating:       a.Method.Activity != nil && a.Method.Activity.Mutating,
			RequestSchema:  in,
			ResponseSchema: out,
			SchemaDigest:   adminaction.SchemaDigest(in, out),
		})
	}
	return m, nil
}

// AdminManifestPath is the manifest file of the fully-qualified proto
// service, relative to the project root and slash-separated.
func AdminManifestPath(service string) string {
	return adminaction.ManifestDir + "/" + adminaction.ManifestFileName(service)
}

// RenderAdminManifests renders the manifest as files keyed by
// slash-separated path relative to the project root: one
// adminaction.Encode document per service declaring an action, so services
// that gain, change or lose actions on two branches touch different files.
// No actions renders no file.
func RenderAdminManifests(actions []AdminActionDef, doc MCPSchemaDoc) (map[string][]byte, error) {
	m, err := BuildAdminManifest(actions, doc)
	if err != nil {
		return nil, err
	}
	byService := map[string][]adminaction.Action{}
	for _, a := range m.Actions {
		byService[a.Service] = append(byService[a.Service], a)
	}
	files := make(map[string][]byte, len(byService))
	for svc, as := range byService {
		b, err := adminaction.Encode(adminaction.Manifest{Schema: adminaction.ManifestSchema, Actions: as})
		if err != nil {
			return nil, err
		}
		files[AdminManifestPath(svc)] = b
	}
	return files, nil
}

// adminFields lists the request's top-level fields that declare
// (forge.v1.admin_field) form options, in declaration order. A field
// declaring only redact (a response concern) is not a form option.
func adminFields(a AdminActionDef) []adminaction.Field {
	var out []adminaction.Field
	for _, f := range a.Service.Schemas[mcpTypeFQ(a.Service, a.Method.InputTypeFQ, a.Method.InputType)] {
		ad := f.Admin
		if ad == nil || (ad.FromRow == "" && !ad.Hidden && ad.Label == "") {
			continue
		}
		out = append(out, adminaction.Field{
			Name:     f.Name,
			JSONName: ad.JSONName,
			Label:    ad.Label,
			FromRow:  ad.FromRow,
			Hidden:   ad.Hidden,
		})
	}
	return out
}

// adminBundle bundles message fq's schema from doc and, for a response,
// marks each property whose field declares debug_redact or
// (forge.v1.admin_field).redact with adminaction.RedactKeyword, and each
// repeated message property declaring (forge.v1.admin_field).row_subject
// with adminaction.RowSubjectKeyword, in the root and in every bundled
// definition. The output is compact JSON with sorted keys, so a regenerate
// is byte-identical.
func adminBundle(doc MCPSchemaDoc, svc ServiceDef, fq string, response bool) (json.RawMessage, error) {
	raw, err := doc.Bundle(fq)
	if err != nil || !response {
		return raw, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	markResponse(root, svc.Schemas[fq])
	if defs, ok := root["$defs"].(map[string]any); ok {
		for name, def := range defs {
			if obj, ok := def.(map[string]any); ok {
				markResponse(obj, svc.Schemas[name])
			}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSpace(buf.Bytes())), nil
}

// markResponse sets adminaction.RedactKeyword on schema's properties for
// the redacted fields, and adminaction.RowSubjectKeyword, to the subject,
// for the repeated message fields declaring row_subject (on any other field
// it marks nothing: there are no rows, and forgeconv-admin-row-subject
// reports it). The plugin keys a property by its protojson name and titles
// it with the proto field name, so either identifies the field.
func markResponse(schema map[string]any, fields []SchemaFieldDef) {
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	for _, f := range fields {
		redact := f.Redacted || (f.Admin != nil && f.Admin.Redact)
		rowSubject := ""
		if f.Admin != nil && f.Repeated && f.Kind == "message" {
			rowSubject = f.Admin.RowSubject
		}
		if !redact && rowSubject == "" {
			continue
		}
		jsonName := naming.ProtoCamelCase(f.Name)
		if f.Admin != nil && f.Admin.JSONName != "" {
			jsonName = f.Admin.JSONName
		}
		for key, p := range props {
			prop, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if key == jsonName || key == f.Name || prop["title"] == f.Name {
				if redact {
					prop[adminaction.RedactKeyword] = true
				}
				if rowSubject != "" {
					prop[adminaction.RowSubjectKeyword] = rowSubject
				}
			}
		}
	}
}
