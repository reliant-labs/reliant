// Package manifest is the admin-action manifest (forge.dev/admin-actions/v1):
// the document `forge generate` writes for the rpcs a project declares as
// admin actions, its encoding, digest and validation. It is
// [github.com/reliant-labs/forge/pkg/adminaction]'s manifest half, and that
// package re-exports every name here; it is its own package so a reader of
// the manifest alone — pkg/release, which records each action in an env's
// shape — imports only the standard library, never the operator-token
// verifier's auth and OpenTelemetry graph.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// ManifestSchema is the manifest document's schema id. ManifestDir is where
// `forge generate` writes a project's manifest, relative to the module root:
// one file per proto service that declares an action, named
// FileName(service), each a Manifest of that service's actions.
// ReadManifest reads them back as one. A project that declares no action
// has no such directory.
//
// One file per service, not one aggregate, so two branches that add actions
// to different services change different files and merge cleanly.
const (
	ManifestSchema = "forge.dev/admin-actions/v1"
	ManifestDir    = "gen/forge_admin_actions"
)

// FileName is the file in ManifestDir holding the actions of the
// fully-qualified proto service: "shop.v1.OrderService.json".
func FileName(service string) string {
	return service + ".json"
}

// MaxBulkRows is the hard ceiling on Action.BulkMaxRows, whatever the proto
// or the env declares.
const MaxBulkRows = 1000

// The Action.Confirm values.
const (
	// ConfirmClick is one confirming click.
	ConfirmClick = "click"
	// ConfirmTyped makes the operator type the env's name.
	ConfirmTyped = "typed"
)

// The Action.Reason values.
const (
	// ReasonRequired records the operator's reason with every run.
	ReasonRequired = "required"
	// ReasonOptional lets the operator run without a reason.
	ReasonOptional = "optional"
)

// RedactKeyword is the JSON Schema keyword `forge generate` sets to true on
// a response property whose field declares debug_redact or
// (forge.v1.admin_field).redact: the app clears it before an operator sees
// the response, and a reader showing a response clears it again.
const RedactKeyword = "x-forge-redact"

// RowSubjectKeyword is the JSON Schema keyword `forge generate` sets on a
// response property whose repeated message field declares
// (forge.v1.admin_field).row_subject, to that subject: each item of the
// list is a row of it, so a reader showing the response as a table offers
// the actions declaring that subject on each row, prefilling their from_row
// fields from the item.
const RowSubjectKeyword = "x-forge-row-subject"

// Manifest is admin actions a project's protos declare: one Action per rpc
// declaring (forge.v1.method).admin, sorted by ID. A file in ManifestDir is
// the Manifest of one service; ReadManifest's is the whole project's.
//
// Readers ignore fields they do not know: a field is only ever added to
// ManifestSchema when a reader that ignores it still reads every action
// correctly; anything else gets a new schema id.
type Manifest struct {
	// Schema is ManifestSchema.
	Schema string `json:"schema"`
	// Actions are the declared actions, sorted by ID.
	Actions []Action `json:"actions"`
}

// Action is one rpc an operator may run. Its policy fields are the proto's
// declaration with the defaults applied, so a reader needs no proto
// knowledge: Confirm is never empty, and Dangerous implies ConfirmTyped.
type Action struct {
	// ID is the rpc's fully-qualified proto name,
	// "shop.v1.OrderService.RefundOrder": the action's stable identity.
	ID string `json:"id"`
	// Procedure is the rpc's Connect procedure,
	// "/shop.v1.OrderService/RefundOrder": the path an operator call is
	// sent to.
	Procedure string `json:"procedure"`
	// Service is the fully-qualified proto service that serves the action,
	// "shop.v1.OrderService"; it joins the service catalog's
	// Process.Serves[].Service to find the workloads that run it.
	Service string `json:"service"`
	// Method is the rpc's name, "RefundOrder".
	Method string `json:"method"`
	// Audience is the service's (forge.v1.service).audience, "user" when it
	// declares none.
	Audience string `json:"audience"`
	// Label is the action's display name: the proto's label, else the rpc
	// name spaced ("Refund order").
	Label string `json:"label"`
	// Help is the rpc's leading proto comment, `forge:` marker lines
	// removed. Each request field's own help is its description in
	// RequestSchema.
	Help string `json:"help,omitempty"`
	// Roles are the operator roles that may run it, as declared.
	Roles []string `json:"roles"`
	// Subject is the table whose data-browser rows offer the action, ""
	// for none.
	Subject string `json:"subject,omitempty"`
	// Fields are the request fields that declare
	// (forge.v1.admin_field) form options, in declaration order.
	Fields []Field `json:"fields,omitempty"`
	// Confirm is ConfirmClick or ConfirmTyped.
	Confirm string `json:"confirm"`
	// Reason is ReasonRequired or ReasonOptional.
	Reason string `json:"reason"`
	// Idempotent: each run carries an Idempotency-Key header the handler
	// may deduplicate on.
	Idempotent bool `json:"idempotent"`
	// Impersonate: the action may run as one of the app's users.
	Impersonate bool `json:"impersonate"`
	// Dangerous: shown in red, typed confirmation, never bulk, never an
	// agent tool.
	Dangerous bool `json:"dangerous"`
	// UserCallable: also served to the app's own users on the public
	// listener; otherwise the rpc is admin-only.
	UserCallable bool `json:"user_callable"`
	// DryRun: the handler honours a dry run.
	DryRun bool `json:"dry_run"`
	// BulkMaxRows is the most rows one bulk run covers, 0 for not
	// bulk-runnable; at most MaxBulkRows.
	BulkMaxRows int `json:"bulk_max_rows"`
	// Mutating is forge/pkg/activity's verdict: the rpc is not named with a
	// read verb and does not declare idempotency_level = NO_SIDE_EFFECTS.
	Mutating bool `json:"mutating"`
	// RequestSchema and ResponseSchema are self-contained JSON Schemas
	// (draft 2020-12) of the request and response in protojson form: each
	// field's leading comment is its description and its buf.validate
	// rules are schema constraints. Response properties a reader must
	// clear carry RedactKeyword.
	RequestSchema  json.RawMessage `json:"request_schema"`
	ResponseSchema json.RawMessage `json:"response_schema"`
	// SchemaDigest is SchemaDigest(RequestSchema, ResponseSchema): it
	// changes exactly when either schema does.
	SchemaDigest string `json:"schema_digest"`
}

// Field is one request field's form options, (forge.v1.admin_field).
type Field struct {
	// Name is the proto field name, "order_id"; JSONName is its property
	// name in RequestSchema and in a request body, "orderId".
	Name     string `json:"name"`
	JSONName string `json:"json_name"`
	// Label is the form label, "" for the field name spaced.
	Label string `json:"label,omitempty"`
	// FromRow is the subject row's column that prefills the field.
	FromRow string `json:"from_row,omitempty"`
	// Hidden fields are not shown in the form.
	Hidden bool `json:"hidden,omitempty"`
}

// SchemaDigest returns the Action.SchemaDigest of a request and response
// schema: "sha256:<hex>" over the compact JSON of request, a newline and the
// compact JSON of response, so the manifest's indentation does not change
// it. Input that is not JSON is hashed as given.
//
// The compact form is HTML-escaped (json.HTMLEscape: <, >, &, U+2028 and
// U+2029 as \u escapes), which is how encoding/json re-encodes a
// json.RawMessage. So a schema carried inside another document — an action
// recorded in a release shape (pkg/release ShapeAdminAction) — still matches
// its digest after that document's json.Marshal.
func SchemaDigest(request, response []byte) string {
	h := sha256.New()
	h.Write(compactJSON(request))
	h.Write([]byte{'\n'})
	h.Write(compactJSON(response))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func compactJSON(b []byte) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return b
	}
	var escaped bytes.Buffer
	json.HTMLEscape(&escaped, buf.Bytes())
	return escaped.Bytes()
}

// Encode returns m as `forge generate` writes it: indented JSON with a
// trailing newline. Equal manifests encode to equal bytes.
func Encode(m Manifest) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("admin actions manifest: %w", err)
	}
	return buf.Bytes(), nil
}

// Digest is "sha256:<hex>" over m's Encode bytes.
func Digest(m Manifest) (string, error) {
	b, err := Encode(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// Decode parses and validates a manifest: the schema id, and for each
// action the facts forge guarantees of what it generates (a consistent
// id, procedure, service and method; known confirm and reason values; a
// bulk bound within MaxBulkRows; JSON Schema objects; a matching
// SchemaDigest; no two actions sharing an id). Fields it does not know are
// ignored (see Manifest). It authenticates nothing: the caller verifies the
// release the bytes came from.
func Decode(raw []byte) (Manifest, error) {
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("admin actions manifest: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return m, fmt.Errorf("admin actions manifest: trailing data after the document")
	}
	if m.Schema != ManifestSchema {
		return m, fmt.Errorf("admin actions manifest: schema %q, want %q", m.Schema, ManifestSchema)
	}
	seen := make(map[string]bool, len(m.Actions))
	for i, a := range m.Actions {
		if err := a.validate(); err != nil {
			return m, fmt.Errorf("admin actions manifest: actions[%d] (%s): %w", i, a.ID, err)
		}
		if seen[a.ID] {
			return m, fmt.Errorf("admin actions manifest: action %s appears twice", a.ID)
		}
		seen[a.ID] = true
	}
	return m, nil
}

// Validate holds one action to what Decode checks of each: a consistent id,
// procedure, service and method, a label, known confirm and reason values,
// a bulk bound within MaxBulkRows, JSON Schema objects and a matching
// SchemaDigest. A reader of an action carried in another document (a release
// shape) holds it to the manifest's guarantees with it.
func (a Action) Validate() error {
	return a.validate()
}

func (a Action) validate() error {
	if a.Service == "" || a.Method == "" {
		return fmt.Errorf("service and method are required")
	}
	if want := a.Service + "." + a.Method; a.ID != want {
		return fmt.Errorf("id %q, want %q", a.ID, want)
	}
	if want := "/" + a.Service + "/" + a.Method; a.Procedure != want {
		return fmt.Errorf("procedure %q, want %q", a.Procedure, want)
	}
	if strings.TrimSpace(a.Label) == "" {
		return fmt.Errorf("label is empty")
	}
	switch a.Confirm {
	case ConfirmClick, ConfirmTyped:
	default:
		return fmt.Errorf("confirm %q is not %q or %q", a.Confirm, ConfirmClick, ConfirmTyped)
	}
	if a.Dangerous && a.Confirm != ConfirmTyped {
		return fmt.Errorf("a dangerous action must confirm %q", ConfirmTyped)
	}
	switch a.Reason {
	case ReasonRequired, ReasonOptional:
	default:
		return fmt.Errorf("reason %q is not %q or %q", a.Reason, ReasonRequired, ReasonOptional)
	}
	if a.BulkMaxRows < 0 || a.BulkMaxRows > MaxBulkRows {
		return fmt.Errorf("bulk_max_rows %d is outside 0..%d", a.BulkMaxRows, MaxBulkRows)
	}
	for name, s := range map[string]json.RawMessage{"request_schema": a.RequestSchema, "response_schema": a.ResponseSchema} {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(s, &obj); err != nil || obj == nil {
			return fmt.Errorf("%s is not a JSON object", name)
		}
	}
	if want := SchemaDigest(a.RequestSchema, a.ResponseSchema); a.SchemaDigest != want {
		return fmt.Errorf("schema_digest %q does not match its schemas (%s)", a.SchemaDigest, want)
	}
	for _, f := range a.Fields {
		if f.Name == "" || f.JSONName == "" {
			return fmt.Errorf("a field has no name or json_name")
		}
	}
	return nil
}

// ReadManifest reads every file in ManifestDir of fsys (a project's module
// root, os.DirFS(dir)) and returns them as one Manifest, its actions sorted
// by ID. found is false when the directory is absent or holds no manifest
// file: the project declares no action. A file that does not Decode, an
// action in a file not named for its service, and an id two files declare
// are errors naming the file.
func ReadManifest(fsys fs.FS) (m Manifest, found bool, err error) {
	m = Manifest{Schema: ManifestSchema, Actions: []Action{}}
	entries, err := fs.ReadDir(fsys, ManifestDir)
	if errors.Is(err, fs.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, fmt.Errorf("admin actions manifest: %w", err)
	}
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := path.Join(ManifestDir, e.Name())
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return m, false, fmt.Errorf("admin actions manifest: %w", err)
		}
		part, err := Decode(raw)
		if err != nil {
			return m, false, fmt.Errorf("%s: %w", name, err)
		}
		for _, a := range part.Actions {
			if want := FileName(a.Service); e.Name() != want {
				return m, false, fmt.Errorf("%s: action %s belongs in %s", name, a.ID, want)
			}
			if prev, dup := seen[a.ID]; dup {
				return m, false, fmt.Errorf("%s: action %s is also in %s", name, a.ID, prev)
			}
			seen[a.ID] = name
			m.Actions = append(m.Actions, a)
		}
		found = true
	}
	sort.Slice(m.Actions, func(i, j int) bool { return m.Actions[i].ID < m.Actions[j].ID })
	return m, found, nil
}
