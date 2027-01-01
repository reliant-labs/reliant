package manifest

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
)

func validAction(service, method string) Action {
	req := json.RawMessage(`{"type":"object","properties":{"orderId":{"type":"string"}}}`)
	resp := json.RawMessage(`{"type":"object"}`)
	return Action{
		ID: service + "." + method, Procedure: "/" + service + "/" + method, Service: service, Method: method,
		Audience: "user", Label: "Refund order", Roles: []string{"billing"},
		Confirm: ConfirmClick, Reason: ReasonRequired,
		RequestSchema: req, ResponseSchema: resp, SchemaDigest: SchemaDigest(req, resp),
	}
}

func encode(t *testing.T, as ...Action) []byte {
	t.Helper()
	b, err := Encode(Manifest{Schema: ManifestSchema, Actions: as})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A manifest round-trips through Encode and Decode, and its schema digest
// survives the indentation Encode gives the schemas.
func TestEncodeDecodeRoundTrip(t *testing.T) {
	a := validAction("shop.v1.OrderService", "RefundOrder")
	a.Fields = []Field{{Name: "order_id", JSONName: "orderId", FromRow: "id", Hidden: true}}
	b := encode(t, a)
	if !strings.HasSuffix(string(b), "}\n") || !strings.Contains(string(b), "\n  \"actions\": [") {
		t.Fatalf("Encode is not indented JSON with a trailing newline:\n%s", b)
	}
	m, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(m.Actions) != 1 || m.Actions[0].ID != a.ID || m.Actions[0].Fields[0] != a.Fields[0] {
		t.Fatalf("round trip = %+v", m)
	}
	again, err := Encode(m)
	if err != nil || string(again) != string(b) {
		t.Fatalf("re-encoding a decoded manifest changed it (%v):\n%s", err, again)
	}
	d1, _ := Digest(m)
	d2, _ := Digest(Manifest{Schema: ManifestSchema, Actions: []Action{a}})
	if d1 != d2 || !strings.HasPrefix(d1, "sha256:") {
		t.Errorf("Digest %q != %q", d1, d2)
	}
}

// Readers ignore fields they do not know (the schema evolves additively).
func TestDecodeIgnoresUnknownFields(t *testing.T) {
	b := strings.Replace(string(encode(t, validAction("a.v1.S", "M"))), `"schema": "forge.dev/admin-actions/v1",`, `"schema": "forge.dev/admin-actions/v1", "later": 1,`, 1)
	b = strings.Replace(b, `"method": "M",`, `"method": "M", "later_field": {"x": true},`, 1)
	if _, err := Decode([]byte(b)); err != nil {
		t.Fatalf("Decode refused unknown fields: %v", err)
	}
}

func TestDecodeRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Action)
		raw  string
		want string
	}{
		"another schema":            {raw: `{"schema":"forge.dev/admin-actions/v2","actions":[]}`, want: "schema"},
		"trailing data":             {raw: `{"schema":"forge.dev/admin-actions/v1","actions":[]} {}`, want: "trailing"},
		"id not service.method":     {edit: func(a *Action) { a.ID = "x" }, want: "id"},
		"procedure not the path":    {edit: func(a *Action) { a.Procedure = "/a.v1.S.M" }, want: "procedure"},
		"no service":                {edit: func(a *Action) { a.Service = "" }, want: "service and method"},
		"empty label":               {edit: func(a *Action) { a.Label = " " }, want: "label"},
		"unknown confirm":           {edit: func(a *Action) { a.Confirm = "double" }, want: "confirm"},
		"dangerous without typed":   {edit: func(a *Action) { a.Dangerous = true }, want: "dangerous"},
		"unknown reason":            {edit: func(a *Action) { a.Reason = "" }, want: "reason"},
		"bulk past the ceiling":     {edit: func(a *Action) { a.BulkMaxRows = MaxBulkRows + 1 }, want: "bulk_max_rows"},
		"negative bulk":             {edit: func(a *Action) { a.BulkMaxRows = -1 }, want: "bulk_max_rows"},
		"schema not an object":      {edit: func(a *Action) { a.RequestSchema = json.RawMessage(`[]`) }, want: "request_schema"},
		"stale digest":              {edit: func(a *Action) { a.SchemaDigest = "sha256:00" }, want: "schema_digest"},
		"a field without json_name": {edit: func(a *Action) { a.Fields = []Field{{Name: "x"}} }, want: "json_name"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := []byte(tc.raw)
			if tc.edit != nil {
				a := validAction("a.v1.S", "M")
				tc.edit(&a)
				raw = encode(t, a)
			}
			if _, err := Decode(raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Decode = %v, want an error naming %q", err, tc.want)
			}
		})
	}
	a := validAction("a.v1.S", "M")
	if _, err := Decode(encode(t, a, a)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a duplicate id: Decode = %v", err)
	}
}

// The digest depends on the schemas' content, not their whitespace.
func TestSchemaDigest(t *testing.T) {
	a := SchemaDigest([]byte(`{"type":"object"}`), []byte(`{}`))
	if b := SchemaDigest([]byte("{\n  \"type\": \"object\"\n}"), []byte(" { } ")); a != b {
		t.Errorf("whitespace changed the digest: %s vs %s", a, b)
	}
	if c := SchemaDigest([]byte(`{"type":"string"}`), []byte(`{}`)); c == a {
		t.Error("a different schema has the same digest")
	}
	if d := SchemaDigest([]byte(`{}`), []byte(`{"type":"object"}`)); d == a {
		t.Error("swapping request and response kept the digest")
	}
}

// An action carried inside another JSON document (a release shape) still
// validates after that document's json.Marshal, which HTML-escapes a
// json.RawMessage's <, > and &: a help text "refunds < 10 & > 0" is common.
func TestSchemaDigestSurvivesReencoding(t *testing.T) {
	a := validAction("a.v1.S", "M")
	a.RequestSchema = json.RawMessage(`{"type":"object","description":"refunds < 10 & > 0 \u2028"}`)
	a.SchemaDigest = SchemaDigest(a.RequestSchema, a.ResponseSchema)
	b, err := json.Marshal(struct {
		Action Action `json:"action"`
	}{a})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `\u003c 10 \u0026`) {
		t.Fatalf("json.Marshal did not escape the schema, so this test proves nothing: %s", b)
	}
	var back struct {
		Action Action `json:"action"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Action.Validate(); err != nil {
		t.Fatalf("a re-encoded action no longer validates: %v", err)
	}
	if back.Action.SchemaDigest != SchemaDigest(back.Action.RequestSchema, back.Action.ResponseSchema) {
		t.Error("re-encoding changed the schema digest")
	}
}

// ReadManifest merges the per-service files into one manifest sorted by id,
// and says when a project has none.
func TestReadManifest(t *testing.T) {
	file := func(svc string) string { return ManifestDir + "/" + FileName(svc) }
	fsys := fstest.MapFS{
		file("b.v1.Users"):         {Data: encode(t, validAction("b.v1.Users", "ResetMFA"))},
		file("a.v1.Orders"):        {Data: encode(t, validAction("a.v1.Orders", "Refund"), validAction("a.v1.Orders", "Cancel"))},
		ManifestDir + "/README.md": {Data: []byte("not a manifest")},
	}
	m, found, err := ReadManifest(fsys)
	if err != nil || !found {
		t.Fatalf("ReadManifest = %v, found %v", err, found)
	}
	var ids []string
	for _, a := range m.Actions {
		ids = append(ids, a.ID)
	}
	if got, want := strings.Join(ids, ","), "a.v1.Orders.Cancel,a.v1.Orders.Refund,b.v1.Users.ResetMFA"; got != want || m.Schema != ManifestSchema {
		t.Errorf("actions = %s, want %s", got, want)
	}

	if m, found, err := ReadManifest(fstest.MapFS{}); err != nil || found || m.Actions == nil || len(m.Actions) != 0 {
		t.Errorf("no manifest dir: %+v %v %v", m, found, err)
	}

	misnamed := fstest.MapFS{file("a.v1.Other"): {Data: encode(t, validAction("a.v1.Orders", "Refund"))}}
	if _, _, err := ReadManifest(misnamed); err == nil || !strings.Contains(err.Error(), "belongs in a.v1.Orders.json") {
		t.Errorf("an action in another service's file: %v", err)
	}
	broken := fstest.MapFS{file("a.v1.Orders"): {Data: []byte(`{"schema":"nope"}`)}}
	if _, _, err := ReadManifest(broken); err == nil || !strings.Contains(err.Error(), "a.v1.Orders.json") {
		t.Errorf("an undecodable file: %v", err)
	}
}
