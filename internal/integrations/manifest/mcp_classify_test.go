package manifest

import (
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The read/write classification order (McpToolMutates): an override, then
// read_tools, then the annotations when trusted, else a write.
func TestMcpToolMutates(t *testing.T) {
	yes, no := true, false
	ro := &reliantv1.McpToolAnnotations{ReadOnlyHint: &yes}
	roDestructive := &reliantv1.McpToolAnnotations{ReadOnlyHint: &yes, DestructiveHint: &yes}
	tool := func(name string, ann *reliantv1.McpToolAnnotations) *reliantv1.McpToolSnapshot {
		return &reliantv1.McpToolSnapshot{Name: name, Annotations: ann}
	}
	cases := []struct {
		name string
		b    *reliantv1.McpBackend
		t    *reliantv1.McpToolSnapshot
		want bool
	}{
		{"unannotated is a write", &reliantv1.McpBackend{}, tool("create", nil), true},
		{"read-only hint, trusted by default", &reliantv1.McpBackend{}, tool("get", ro), false},
		{"read-only hint, trusted", &reliantv1.McpBackend{TrustAnnotations: &yes}, tool("get", ro), false},
		{"read-only hint, not trusted", &reliantv1.McpBackend{TrustAnnotations: &no}, tool("get", ro), true},
		{"read-only and destructive is a write", &reliantv1.McpBackend{}, tool("purge", roDestructive), true},
		{"read_tools name", &reliantv1.McpBackend{TrustAnnotations: &no, ReadTools: []string{"get_campaign"}}, tool("get_campaign", nil), false},
		{"read_tools glob", &reliantv1.McpBackend{TrustAnnotations: &no, ReadTools: []string{"list_*"}}, tool("list_accounts", nil), false},
		{"read_tools glob, no match", &reliantv1.McpBackend{TrustAnnotations: &no, ReadTools: []string{"list_*"}}, tool("update_campaign", ro), true},
		{"override write beats read_tools", &reliantv1.McpBackend{ReadTools: []string{"get_*"}, Tools: map[string]*reliantv1.McpToolOverride{"get_token": {Mutates: &yes}}}, tool("get_token", ro), true},
		{"override read beats annotations", &reliantv1.McpBackend{TrustAnnotations: &no, Tools: map[string]*reliantv1.McpToolOverride{"ping": {Mutates: &no}}}, tool("ping", nil), false},
	}
	for _, c := range cases {
		if got := McpToolMutates(c.b, c.t); got != c.want {
			t.Errorf("%s: mutates = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMcpReadToolsLoadRules(t *testing.T) {
	const include = `include: ["*"]`
	with := func(extra string) string { return strings.Replace(mcpBase, include, include+"\n"+extra, 1) }
	for name, c := range map[string]struct{ doc, want string }{
		"star":              {with(`  read_tools: ["*"]`), "every tool a read"},
		"empty":             {with(`  read_tools: [""]`), "read_tools[0] is empty"},
		"bad glob":          {with(`  read_tools: ["who[am"]`), "not a valid glob"},
		"matches nothing":   {with(`  read_tools: ["get_*"]`), "matches no tool"},
		"destructive match": {strings.Replace(with(`  read_tools: ["create-*"]`), "      input_schema: { type: object, properties: { values: { type: object } } }", "      input_schema: { type: object, properties: { values: { type: object } } }\n      annotations: { destructive_hint: true }", 1), "marks destructive"},
	} {
		if _, err := Parse([]byte(c.doc), TrustCurated); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}

	// With annotations untrusted, only read_tools and overrides make a read.
	doc := with("  trust_annotations: false\n  confirm: mutating\n  read_tools: [search-*]")
	m, err := Parse([]byte(doc), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	for id, wantMutates := range map[string]bool{"whoami": true, "search_records": false, "create_record": true} {
		a := actionByID(t, m, id)
		if a.GetMutates() != wantMutates {
			t.Errorf("%s: mutates %v, want %v", id, a.GetMutates(), wantMutates)
		}
		if wantConfirm := map[bool]string{true: ConfirmAlways, false: ConfirmNever}[wantMutates]; a.GetConfirm() != wantConfirm {
			t.Errorf("%s: confirm %q, want %q", id, a.GetConfirm(), wantConfirm)
		}
	}

	// A destructive tool matched by a glob loads once its override decides it.
	ok := strings.Replace(with("  read_tools: [\"create-*\"]\n  tools: { create-record: { mutates: true } }"),
		"      input_schema: { type: object, properties: { values: { type: object } } }",
		"      input_schema: { type: object, properties: { values: { type: object } } }\n      annotations: { destructive_hint: true }", 1)
	m, err = Parse([]byte(ok), TrustCurated)
	if err != nil {
		t.Fatalf("an override must decide a destructive match: %v", err)
	}
	a := actionByID(t, m, "create_record")
	if !a.GetMutates() || !McpDestructive(m, a) {
		t.Errorf("create_record: mutates %v destructive %v, want both", a.GetMutates(), McpDestructive(m, a))
	}
	if McpDestructive(m, actionByID(t, m, "whoami")) {
		t.Error("whoami is not destructive")
	}
}

func TestManifestFeature(t *testing.T) {
	gated := strings.Replace(mcpBase, "display_name: Acme\n", "display_name: Acme\nfeature: gtm\n", 1)
	m, err := Parse([]byte(gated), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	if m.GetFeature() != FeatureGTM {
		t.Errorf("feature = %q", m.GetFeature())
	}
	if _, err := Parse([]byte(strings.Replace(gated, "feature: gtm", "feature: ads", 1)), TrustCurated); err == nil || !strings.Contains(err.Error(), `feature "ads" must be one of gtm`) {
		t.Errorf("an unknown feature must be refused, got %v", err)
	}
	user := `
id: acme
version: 1
feature: gtm
actions:
  - { id: me, placement: daemon, params: { type: object }, request: { method: GET, url: "https://acme.example/me" } }
`
	if _, err := Parse([]byte(user), TrustUser); err == nil || !strings.Contains(err.Error(), "curated") {
		t.Errorf("a user manifest may not name a feature, got %v", err)
	}
}
