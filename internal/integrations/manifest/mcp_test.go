package manifest

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/mcp/golden")

// mcpFixtures is testdata/mcp with the real Google snapshots from the catalog
// laid over it, so the goldens pin what the checked-in snapshots expand to: a
// snapshot refresh shows up here as a reviewed golden diff.
func mcpFixtures(t *testing.T) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	root := filepath.Join("testdata", "mcp")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if strings.HasPrefix(rel, "golden"+string(filepath.Separator)) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fsys[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"google_drive", "google_docs"} {
		b, err := os.ReadFile(filepath.Join("..", "catalog", id, "mcp_tools.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		fsys[id+"/mcp_tools.yaml"] = &fstest.MapFile{Data: b}
	}
	return fsys
}

func loadMcpFixtures(t *testing.T) map[string]*reliantv1.IntegrationManifest {
	t.Helper()
	ms, err := LoadFS(mcpFixtures(t), TrustCurated)
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	out := map[string]*reliantv1.IntegrationManifest{}
	for _, m := range ms {
		out[m.GetId()] = m
	}
	return out
}

// goldenAction is what a golden pins of one derived action. Params and the
// description are checked against the snapshot instead (TestMcpExpansion),
// so a golden stays readable.
type goldenAction struct {
	ID          string   `json:"id"`
	ToolName    string   `json:"tool_name"`
	McpTool     string   `json:"mcp_tool"`
	Placement   string   `json:"placement"`
	Executor    string   `json:"executor"`
	Mutates     bool     `json:"mutates"`
	Confirm     string   `json:"confirm"`
	DisplayName string   `json:"display_name"`
	Summary     string   `json:"summary"`
	Keywords    []string `json:"keywords,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	ParamOrder  []string `json:"param_order"`
	AgentOnly   bool     `json:"agent_only"`
}

func TestMcpExpansionGoldens(t *testing.T) {
	ms := loadMcpFixtures(t)
	for _, id := range []string{"google_drive", "google_docs", "attio"} {
		t.Run(id, func(t *testing.T) {
			m := ms[id]
			var got []goldenAction
			for _, a := range m.GetActions() {
				got = append(got, goldenAction{
					ID: a.GetId(), ToolName: ToolName(m, a), McpTool: a.GetMcpTool(),
					Placement: a.GetPlacement(), Executor: a.GetExecutor(), Mutates: a.GetMutates(),
					Confirm: a.GetConfirm(), DisplayName: a.GetDisplayName(), Summary: a.GetSummary(),
					Keywords: a.GetKeywords(), Tags: a.GetTool().GetTags(), ParamOrder: a.GetParamOrder(),
					AgentOnly: AgentOnly(m, a),
				})
			}
			b, err := json.MarshalIndent(got, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			b = append(b, '\n')
			file := filepath.Join("testdata", "mcp", "golden", id+".json")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/integrations/manifest -run TestMcpExpansionGoldens -update)", err)
			}
			if !bytes.Equal(b, want) {
				t.Errorf("%s differs from the expansion (rerun with -update and review the diff):\n%s", file, b)
			}
		})
	}
}

// Each selected tool becomes one server-placed go:mcp action whose params
// are the snapshot's input_schema plus the connection param, appended after
// the hand-written actions.
func TestMcpExpansion(t *testing.T) {
	ms := loadMcpFixtures(t)

	drive := ms["google_drive"]
	if n, want := len(drive.GetActions()), len(drive.GetMcp().GetSnapshot()); n != want || n != 18 {
		t.Fatalf("google_drive has %d actions, want one per snapshot tool (%d, 18)", n, want)
	}
	for _, a := range drive.GetActions() {
		snap, ok := McpSnapshotTool(drive, a.GetMcpTool())
		if !ok {
			t.Fatalf("%s: mcp_tool %q is not in the snapshot", a.GetId(), a.GetMcpTool())
		}
		want := inlineSchemaRefs(snap.GetInputSchema())
		props := want.GetFields()["properties"].GetStructValue()
		if props == nil {
			props = &structpb.Struct{Fields: map[string]*structpb.Value{}}
			want.Fields["properties"] = structpb.NewStructValue(props)
		}
		props.Fields["connection"] = a.GetParams().GetFields()["properties"].GetStructValue().GetFields()["connection"]
		if props.Fields["connection"] == nil {
			t.Fatalf("%s: no connection param", a.GetId())
		}
		if !proto.Equal(a.GetParams(), want) {
			t.Errorf("%s: params are not the snapshot input_schema plus connection", a.GetId())
		}
		if a.GetDescription() != snap.GetDescription() {
			t.Errorf("%s: description is not the vendor's", a.GetId())
		}
		if a.GetOutput() != nil || a.GetRequest() != nil {
			t.Errorf("%s: a derived action has no output or request", a.GetId())
		}
		if !strings.HasPrefix(ToolName(drive, a), "google_drive__") {
			t.Errorf("%s: tool name %q", a.GetId(), ToolName(drive, a))
		}
	}
	// update_file's schema refers to a definition; the derived action's is
	// self-contained, and the snapshot keeps its own.
	upf := actionByID(t, drive, "update_file")
	if b, _ := json.Marshal(upf.GetParams()); bytes.Contains(b, []byte(`"$ref"`)) || bytes.Contains(b, []byte(`"$defs"`)) {
		t.Errorf("update_file params keep a $ref or $defs: %s", b)
	}
	if got := upf.GetParams().GetFields()["properties"].GetStructValue().GetFields()["downloadRestriction"].GetStructValue(); got.GetFields()["properties"].GetStructValue().GetFields()["restrictedReader"] == nil ||
		!strings.Contains(got.GetFields()["description"].GetStringValue(), "Only the file's owner") {
		t.Errorf("downloadRestriction is the inlined definition with its own description, got %v", got)
	}
	if snap, _ := McpSnapshotTool(drive, "update_file"); snap.GetInputSchema().GetFields()["$defs"] == nil {
		t.Error("expansion modified the snapshot's input_schema")
	}
	desc := ms["google_drive"].GetConnection().GetUse()
	if desc.GetIntegration() != "google" {
		t.Fatalf("use = %v", desc)
	}

	docs := ms["google_docs"]
	upd := actionByID(t, docs, "update_doc")
	if !strings.HasPrefix(upd.GetDescription(), "Updates a Google Doc") || utf8.RuneCountInString(upd.GetDescription()) > MaxMcpToolDescription {
		t.Errorf("update_doc takes its curated description, got %d characters", utf8.RuneCountInString(upd.GetDescription()))
	}
	if read := actionByID(t, docs, "read_doc"); read.GetDisplayName() != "Reads a document" {
		t.Errorf("read_doc display name %q: the title, without its trailing period", read.GetDisplayName())
	}

	attio := ms["attio"]
	if got := attio.GetActions()[0].GetId(); got != "note.add" {
		t.Fatalf("hand-written actions come first, got %q", got)
	}
	note := attio.GetActions()[0]
	if AgentOnly(attio, note) {
		t.Error("a hand-written go:mcp action is not agent-only")
	}
	if !slices.Equal(note.GetParamOrder(), []string{"record_id", "body"}) {
		t.Errorf("hand-written param_order = %v", note.GetParamOrder())
	}
	for _, excluded := range []string{"delete_task", "query_particle_sql"} {
		for _, a := range attio.GetActions() {
			if a.GetId() == excluded {
				t.Errorf("%s is excluded and must not expand", excluded)
			}
		}
	}
	if s := actionByID(t, attio, "search_records").GetSummary(); len(s) > 200 || !strings.HasSuffix(s, "…") || strings.Contains(s, "\n") {
		t.Errorf("a long first sentence is clipped to one line of at most 200 bytes, got %q", s)
	}
	if got := actionByID(t, attio, "records.list"); ToolName(attio, got) != "attio_records" || got.GetMcpTool() != "list-records" {
		t.Errorf("overridden id and tool name: %s %s", ToolName(attio, got), got.GetMcpTool())
	}

	// Validate holds an expanded manifest to the same rules again without
	// expanding twice (ProvidersFromCatalog re-validates the catalog).
	for id, m := range ms {
		if err := Validate(m, TrustCurated); err != nil {
			t.Errorf("%s: re-validating a loaded manifest: %v", id, err)
		}
	}
}

func actionByID(t *testing.T, m *reliantv1.IntegrationManifest, id string) *reliantv1.ActionSpec {
	t.Helper()
	for _, a := range m.GetActions() {
		if a.GetId() == id {
			return a
		}
	}
	t.Fatalf("%s has no action %q", m.GetId(), id)
	return nil
}

// AgentOnly is a function of the manifest alone, so it survives a clone.
func TestAgentOnlySurvivesClone(t *testing.T) {
	m := proto.Clone(loadMcpFixtures(t)["attio"]).(*reliantv1.IntegrationManifest)
	if !AgentOnly(m, actionByID(t, m, "create_record")) || AgentOnly(m, actionByID(t, m, "note.add")) {
		t.Fatal("AgentOnly must hold on a cloned manifest")
	}
	if AgentOnly(&reliantv1.IntegrationManifest{}, &reliantv1.ActionSpec{Id: "x", Executor: McpExecutor, McpTool: "x"}) {
		t.Fatal("no mcp block, nothing is derived")
	}
}

// mcpBase is the smallest manifest the rule tests mutate: it loads.
const mcpBase = `
id: acme
version: 1
display_name: Acme
connection:
  base_url: https://mcp.acme.example
  auth:
    - mcp_oauth:
        authorization_server: https://app.acme.example
        scopes: [openid, offline_access, mcp]
  probe: { mcp_tool: whoami, external_id: response.id }
mcp:
  url: https://mcp.acme.example/mcp
  include: ["*"]
  snapshot:
    - name: whoami
      title: Who am I
      description: Identify the member.
      input_schema: { type: object }
      annotations: { read_only_hint: true }
    - name: search-records
      description: Search records. Returns matches.
      input_schema:
        type: object
        properties:
          query: { type: string }
          limit: { type: integer }
      annotations: { read_only_hint: true }
    - name: create-record
      description: Create a record.
      input_schema: { type: object, properties: { values: { type: object } } }
`

func TestMcpBaseLoads(t *testing.T) {
	m, err := Parse([]byte(mcpBase), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.GetActions()) != 3 {
		t.Fatalf("got %d actions", len(m.GetActions()))
	}
	sr := actionByID(t, m, "search_records")
	if !slices.Equal(sr.GetParamOrder(), []string{"query", "limit", "connection"}) {
		t.Errorf("param_order = %v: the snapshot's declared order, then connection", sr.GetParamOrder())
	}
	if sr.GetDisplayName() != "search-records" || sr.GetSummary() != "Search records." {
		t.Errorf("display name %q (the name, with no title), summary %q (the first sentence)", sr.GetDisplayName(), sr.GetSummary())
	}
}

// Each §2.3 rule, failing first: mcpBase loads (TestMcpBaseLoads), and each
// edit below breaks exactly one rule.
func TestMcpLoadRules(t *testing.T) {
	sub := func(pairs ...string) string {
		doc := mcpBase
		for i := 0; i+1 < len(pairs); i += 2 {
			if !strings.Contains(doc, pairs[i]) {
				t.Fatalf("fixture edit %q matches nothing", pairs[i])
			}
			doc = strings.Replace(doc, pairs[i], pairs[i+1], 1)
		}
		return doc
	}
	const url = "url: https://mcp.acme.example/mcp"
	const include = `include: ["*"]`
	const longDesc = "description: Create a record."
	cases := map[string]struct{ doc, want string }{
		// 2. Endpoint and enums.
		"url not https":       {sub(url, "url: http://mcp.acme.example/mcp"), "mcp.url"},
		"url userinfo":        {sub(url, "url: https://u:p@mcp.acme.example/mcp"), "userinfo"},
		"url templated":       {sub(url, `url: "https://mcp.acme.example/{{ params.x }}"`), "may be interpolated"},
		"url host off-base":   {sub(url, "url: https://other.example/mcp"), `mcp.url host "other.example" is outside`},
		"url any public host": {sub("  base_url: https://mcp.acme.example\n", "  allow_any_public_host: true\n", "  auth:\n    - mcp_oauth:\n        authorization_server: https://app.acme.example\n        scopes: [openid, offline_access, mcp]\n  probe: { mcp_tool: whoami, external_id: response.id }\n", ""), "allow_any_public_host"},
		"transport":           {sub(include, include+"\n  transport: sse"), "mcp.transport"},
		"elicitation":         {sub(include, include+"\n  elicitation: url"), "mcp.elicitation"},
		"confirm":             {sub(include, include+"\n  confirm: sometimes"), "mcp.confirm"},
		"timeout high":        {sub(include, include+"\n  timeout_seconds: 121"), "timeout_seconds"},
		"timeout negative":    {sub(include, include+"\n  timeout_seconds: -1"), "timeout_seconds"},
		"max response bytes":  {sub(include, include+"\n  max_response_bytes: 10485761"), "max_response_bytes"},
		"override confirm":    {sub(include, include+"\n  tools: { whoami: { confirm: mutating } }"), "mcp.tools.whoami.confirm"},
		"override tool name":  {sub(include, include+"\n  tools: { whoami: { tool_name: \"bad name\" } }"), "tool_name"},
		"no snapshot":         {mcpBase[:strings.Index(mcpBase, "  snapshot:")], "mcp.snapshot is required"},
		"snapshot dup":        {sub("- name: create-record", "- name: whoami"), "listed twice"},
		"snapshot name empty": {sub("- name: create-record", "- name: \"\""), "name is required"},
		// 3. Tool names exist.
		"include empty":    {sub(include, "include: []"), "mcp.include is required"},
		"include unknown":  {sub(include, "include: [whoami, nope]"), `"nope" is not a tool`},
		"include star mix": {sub(include, `include: ["*", whoami]`), "only entry"},
		"include dup":      {sub(include, "include: [whoami, whoami]"), "listed twice"},
		"exclude unknown":  {sub(include, include+"\n  exclude: [nope]"), "mcp.exclude"},
		"override unknown": {sub(include, include+"\n  tools: { nope: { mutates: true } }"), "mcp.tools"},
		// 4. Ids and names.
		"id collides with hand-written": {sub("mcp:\n", "actions:\n  - { id: whoami, placement: server, executor: go:acme.x, params: { type: object } }\nmcp:\n"), "already taken"},
		"ids collide between tools":     {sub("- name: create-record", "- name: search_records"), "already taken"},
		"id not an action id":           {sub("- name: create-record", "- name: 2fa-reset"), "set mcp.tools.2fa-reset.id"},
		"tool name too long":            {sub("- name: create-record", "- name: "+strings.Repeat("x", 60)), "at most 64"},
		"override id invalid":           {sub(include, include+"\n  tools: { whoami: { id: Who } }"), "must match"},
		// 5. Reserved param.
		"connection property": {sub("query: { type: string }", "connection: { type: string }"), "reserves"},
		// 6. Long descriptions.
		"long vendor description":   {sub(longDesc, "description: "+strings.Repeat("x", MaxMcpToolDescription+1)), "set a curated mcp.tools.create-record.description"},
		"long override description": {sub(include, include+"\n  tools: { whoami: { description: "+strings.Repeat("y", MaxMcpToolDescription+1)+" } }"), "at most 4096"},
		// 7. Executor link.
		"go:mcp without mcp_tool":  {sub("mcp:\n", "actions:\n  - { id: hand, placement: server, executor: go:mcp, params: { type: object } }\nmcp:\n"), "needs mcp_tool"},
		"mcp_tool without go:mcp":  {sub("mcp:\n", "actions:\n  - { id: hand, placement: server, executor: go:acme.x, mcp_tool: whoami, params: { type: object } }\nmcp:\n"), "mcp_tool needs executor"},
		"mcp_tool not in snapshot": {sub("mcp:\n", "actions:\n  - { id: hand, placement: server, executor: go:mcp, mcp_tool: nope, params: { type: object } }\nmcp:\n"), `mcp_tool "nope" is not a tool`},
		// 8. Confirm values.
		"action confirm value":     {sub("mcp:\n", "actions:\n  - { id: hand, placement: server, confirm: mutating, executor: go:acme.x, params: { type: object } }\nmcp:\n"), "confirm"},
		"action confirm on daemon": {sub("mcp:\n", "actions:\n  - { id: hand, placement: daemon, confirm: always, params: { type: object }, request: { method: GET, url: \"https://x.example/\" } }\nmcp:\n"), "confirmation pause runs on the server"},
		// 11. mcp_oauth.
		"mcp_oauth twice":              {sub("  probe:", "    - mcp_oauth: { scopes: [mcp] }\n  probe:"), "declared twice"},
		"mcp_oauth server not https":   {sub("authorization_server: https://app.acme.example", "authorization_server: http://app.acme.example"), "authorization_server"},
		"mcp_oauth resource":           {sub("scopes: [openid, offline_access, mcp]", "scopes: [openid, offline_access, mcp]\n        resource: maybe"), "resource"},
		"mcp_oauth registration":       {sub("scopes: [openid, offline_access, mcp]", "scopes: [openid, offline_access, mcp]\n        client_registration: [dcr, magic]"), "client_registration[1]"},
		"mcp_oauth registration dup":   {sub("scopes: [openid, offline_access, mcp]", "scopes: [openid, offline_access, mcp]\n        client_registration: [dcr, dcr]"), "each once"},
		"mcp_oauth reserved param":     {sub("scopes: [openid, offline_access, mcp]", "scopes: [openid, offline_access, mcp]\n        authorize_params: { state: x }"), "set by the flow"},
		"mcp_oauth resource param":     {sub("scopes: [openid, offline_access, mcp]", "scopes: [openid, offline_access, mcp]\n        authorize_params: { resource: x }"), "set by the flow"},
		"mcp_oauth bad scope":          {sub("scopes: [openid, offline_access, mcp]", "scopes: [\"openid mcp\"]"), "one non-empty scope"},
		"mcp_oauth without probe":      {sub("  probe: { mcp_tool: whoami, external_id: response.id }\n", ""), "connection.probe is required"},
		"probe tool not in snapshot":   {sub("mcp_tool: whoami", "mcp_tool: nope"), `probe.mcp_tool "nope"`},
		"probe tool with url":          {sub("mcp_tool: whoami,", "mcp_tool: whoami, path: /me,"), "takes no url"},
		"probe tool without mcp_oauth": {sub("    - mcp_oauth:\n        authorization_server: https://app.acme.example\n        scopes: [openid, offline_access, mcp]\n", "    - api_key: { in: header, name: X-Key }\n"), "needs an mcp_oauth"},
		"mcp_oauth without mcp": {
			`
id: acme
version: 1
connection:
  base_url: https://mcp.acme.example
  auth: [ { mcp_oauth: { scopes: [mcp] } } ]
  probe: { path: /me, external_id: response.id }
actions:
  - { id: me, placement: server, params: { type: object }, request: { method: GET, path: /me } }
`, "needs an mcp block"},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.doc), TrustCurated)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}

	// 4. Each id or name problem is fixed with an override.
	for name, doc := range map[string]string{
		"id collision": sub("- name: create-record", "- name: search_records", include, include+"\n  tools: { search_records: { id: search_records_exact } }"),
		"invalid id":   sub("- name: create-record", "- name: 2fa-reset", include, include+"\n  tools: { 2fa-reset: { id: two_factor_reset } }"),
		"long name":    sub("- name: create-record", "- name: "+strings.Repeat("x", 60), include, include+"\n  tools: { "+strings.Repeat("x", 60)+": { tool_name: acme_long } }"),
		"exclusion":    sub("query: { type: string }", "connection: { type: string }", include, include+"\n  exclude: [search-records]"),
		"long desc":    sub(longDesc, "description: "+strings.Repeat("x", MaxMcpToolDescription+1), include, include+"\n  tools: { create-record: { description: Create a record. } }"),
	} {
		if _, err := Parse([]byte(doc), TrustCurated); err != nil {
			t.Errorf("%s: the override must fix it: %v", name, err)
		}
	}
}

// 1. Trust: only curated manifests may declare mcp or mcp_oauth.
func TestMcpRefusedForUserManifests(t *testing.T) {
	if _, err := Parse([]byte(mcpBase), TrustUser); err == nil || !strings.Contains(err.Error(), "curated") {
		t.Fatalf("a user manifest with mcp must fail naming curated, got %v", err)
	}
	doc := `
id: acme
version: 1
connection:
  base_url: https://mcp.acme.example
  auth: [ { mcp_oauth: { scopes: [mcp] } } ]
  probe: { path: /me, external_id: response.id }
actions:
  - { id: me, placement: daemon, params: { type: object }, request: { method: GET, url: "https://mcp.acme.example/me" } }
`
	if _, err := Parse([]byte(doc), TrustUser); err == nil || !strings.Contains(err.Error(), "curated") {
		t.Fatalf("a user manifest with mcp_oauth must fail naming curated, got %v", err)
	}
}

func TestMcpConfirmResolution(t *testing.T) {
	cases := []struct {
		policy, override string
		mutates          bool
		want             string
	}{
		{"", "", true, ConfirmNever},
		{"", "", false, ConfirmNever},
		{ConfirmNever, "", true, ConfirmNever},
		{ConfirmMutating, "", true, ConfirmAlways},
		{ConfirmMutating, "", false, ConfirmNever},
		{ConfirmAlways, "", false, ConfirmAlways},
		{ConfirmMutating, ConfirmNever, true, ConfirmNever},
		{ConfirmNever, ConfirmAlways, false, ConfirmAlways},
		{"", ConfirmAlways, false, ConfirmAlways},
	}
	for _, c := range cases {
		b := &reliantv1.McpBackend{Confirm: c.policy}
		var o *reliantv1.McpToolOverride
		if c.override != "" {
			o = &reliantv1.McpToolOverride{Confirm: c.override}
		}
		if got := mcpConfirm(b, o, c.mutates); got != c.want {
			t.Errorf("mcp.confirm %q, override %q, mutates %v: got %q, want %q", c.policy, c.override, c.mutates, got, c.want)
		}
	}

	// End to end through the loader: create-record has no annotations, so
	// it mutates; mutating confirms it, and an override wins.
	doc := strings.Replace(mcpBase, `include: ["*"]`, "include: [\"*\"]\n  confirm: mutating\n  tools: { search-records: { mutates: true, confirm: never } }", 1)
	m, err := Parse([]byte(doc), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]struct {
		mutates bool
		confirm string
	}{
		"create_record":  {true, ConfirmAlways},
		"whoami":         {false, ConfirmNever},
		"search_records": {true, ConfirmNever},
	} {
		a := actionByID(t, m, id)
		if a.GetMutates() != want.mutates || a.GetConfirm() != want.confirm {
			t.Errorf("%s: mutates %v confirm %q, want %v %q", id, a.GetMutates(), a.GetConfirm(), want.mutates, want.confirm)
		}
	}
}

// 9 and 10: connection.use, and manifests that only hold a grant.
func TestConnectionUseRules(t *testing.T) {
	// Single-manifest rules (Validate).
	useDoc := strings.Replace(mcpBase, `  auth:
    - mcp_oauth:
        authorization_server: https://app.acme.example
        scopes: [openid, offline_access, mcp]
  probe: { mcp_tool: whoami, external_id: response.id }
`, "  use: { integration: google, scopes: [https://www.googleapis.com/auth/drive] }\n", 1)
	if _, err := Parse([]byte(useDoc), TrustCurated); err != nil {
		t.Fatalf("a use manifest loads on its own: %v", err)
	}
	for name, c := range map[string]struct{ doc, want string }{
		"use and auth":  {strings.Replace(mcpBase, "  probe:", "  use: { integration: google, scopes: [x] }\n  probe:", 1), "mutually exclusive"},
		"use no scopes": {strings.Replace(useDoc, "scopes: [https://www.googleapis.com/auth/drive]", "scopes: []", 1), "use.scopes is required"},
		"use bad scope": {strings.Replace(useDoc, "scopes: [https://www.googleapis.com/auth/drive]", `scopes: ["a b"]`, 1), "one non-empty scope"},
		"use bad id":    {strings.Replace(useDoc, "integration: google", "integration: Google", 1), "use.integration"},
		"no actions, no auth": {`
id: lonely
version: 1
connection:
  use: { integration: google, scopes: [x] }
`, "at least one action or trigger"},
	} {
		if _, err := Parse([]byte(c.doc), TrustCurated); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}

	// Cross-manifest rules (LoadFS).
	fsys := mcpFixtures(t)
	load := func(edit func(fstest.MapFS)) error {
		f := fstest.MapFS{}
		for k, v := range fsys {
			f[k] = v
		}
		edit(f)
		_, err := LoadFS(f, TrustCurated)
		return err
	}
	if err := load(func(fstest.MapFS) {}); err != nil {
		t.Fatalf("the fixtures load: %v", err)
	}
	replace := func(f fstest.MapFS, file, old, new string) {
		s := string(f[file].Data)
		if !strings.Contains(s, old) {
			t.Fatalf("%s: edit %q matches nothing", file, old)
		}
		f[file] = &fstest.MapFile{Data: []byte(strings.Replace(s, old, new, 1))}
	}
	for name, c := range map[string]struct {
		edit func(fstest.MapFS)
		want string
	}{
		"use names a missing integration": {func(f fstest.MapFS) {
			replace(f, "google_docs/manifest.yaml", "integration: google", "integration: gooogle")
		}, `"gooogle" is not a loaded integration`},
		"use names a non-oauth2 integration": {func(f fstest.MapFS) {
			replace(f, "google_docs/manifest.yaml", "integration: google", "integration: attio")
		}, "must connect with oauth2"},
		"connection-only manifest nobody uses": {func(f fstest.MapFS) {
			delete(f, "google_drive/manifest.yaml")
			delete(f, "google_drive/mcp_tools.yaml")
			delete(f, "google_docs/manifest.yaml")
			delete(f, "google_docs/mcp_tools.yaml")
		}, `manifest "google": it has no actions or triggers`},
	} {
		if err := load(c.edit); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}
}

func TestFirstSentenceAndClip(t *testing.T) {
	for in, want := range map[string]string{
		"Search records. Returns matches.": "Search records.",
		"One line\nwrapped. Second.":       "One line wrapped.",
		"Para one\n\nPara two.":            "Para one",
		"Version 1.2 is out":               "Version 1.2 is out",
		"":                                 "",
		strings.Repeat("word ", 60):        strings.TrimSpace(strings.Repeat("word ", 39)) + "…",
		strings.Repeat("é", 150):           strings.Repeat("é", 98) + "…",
	} {
		got := firstSentence(in)
		if got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", in, got, want)
		}
		if len(got) > 200 || !utf8.ValidString(got) {
			t.Errorf("firstSentence(%q) = %q: over 200 bytes or invalid UTF-8", in, got)
		}
	}
}

// inlineSchemaRefs makes a tool's input schema self-contained: local refs,
// nested ones included, become the definition they name, keys beside a ref
// win, a recursive or too-deep ref is cut to a permissive object, literal
// data is left alone, and the input is not modified.
func TestInlineSchemaRefs(t *testing.T) {
	chain := `"$defs": {`
	for i := 0; i <= maxSchemaRefDepth; i++ {
		chain += fmt.Sprintf(`"L%d": {"type": "object", "properties": {"next": {"$ref": "#/$defs/L%d"}}},`, i, i+1)
	}
	chain += fmt.Sprintf(`"L%d": {"type": "string"}}`, maxSchemaRefDepth+1)

	for name, c := range map[string]struct{ in, want string }{
		"nested refs and a sibling description": {
			in: `{"type": "object", "$defs": {
				"Outer": {"type": "object", "description": "outer", "properties": {"inner": {"$ref": "#/$defs/Inner"}}},
				"Inner": {"type": "string", "enum": ["a", "b"]}},
				"properties": {"o": {"$ref": "#/$defs/Outer", "description": "mine"}, "list": {"type": "array", "items": {"$ref": "#/$defs/Inner"}}}}`,
			want: `{"type": "object", "properties": {
				"o": {"type": "object", "description": "mine", "properties": {"inner": {"type": "string", "enum": ["a", "b"]}}},
				"list": {"type": "array", "items": {"type": "string", "enum": ["a", "b"]}}}}`,
		},
		"combinators and draft-07 definitions": {
			in:   `{"definitions": {"A": {"type": "integer"}}, "anyOf": [{"$ref": "#/definitions/A"}, {"type": "null"}], "additionalProperties": {"$ref": "#/definitions/A"}}`,
			want: `{"anyOf": [{"type": "integer"}, {"type": "null"}], "additionalProperties": {"type": "integer"}}`,
		},
		"a recursive ref is cut at its first repeat": {
			in: `{"$defs": {"Node": {"type": "object", "properties": {"name": {"type": "string"}, "children": {"type": "array", "items": {"$ref": "#/$defs/Node"}}}}},
				"properties": {"root": {"$ref": "#/$defs/Node"}}}`,
			want: `{"properties": {"root": {"type": "object", "properties": {"name": {"type": "string"}, "children": {"type": "array", "items": {"type": "object"}}}}}}`,
		},
		"a dangling or foreign ref is cut": {
			in:   `{"properties": {"a": {"$ref": "#/$defs/Missing", "description": "d"}, "b": {"$ref": "https://example.com/s.json"}}}`,
			want: `{"properties": {"a": {"type": "object", "description": "d"}, "b": {"type": "object"}}}`,
		},
		"literal data that looks like a ref is left alone": {
			in:   `{"$defs": {"A": {"type": "string"}}, "properties": {"p": {"type": "object", "default": {"$ref": "#/$defs/A"}, "enum": [{"$defs": 1}]}}}`,
			want: `{"properties": {"p": {"type": "object", "default": {"$ref": "#/$defs/A"}, "enum": [{"$defs": 1}]}}}`,
		},
		"a definition name with a slash is pointer-escaped": {
			in:   `{"$defs": {"a/b": {"type": "boolean"}}, "properties": {"p": {"$ref": "#/$defs/a~1b"}}}`,
			want: `{"properties": {"p": {"type": "boolean"}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			in, want := mustStruct(t, c.in), mustStruct(t, c.want)
			before := proto.Clone(in)
			got := inlineSchemaRefs(in)
			if !proto.Equal(got, want) {
				g, _ := json.Marshal(got)
				t.Errorf("got  %s\nwant %s", g, c.want)
			}
			if !proto.Equal(in, before) {
				t.Error("the input schema was modified")
			}
		})
	}

	t.Run("a chain deeper than the limit is cut there", func(t *testing.T) {
		got := inlineSchemaRefs(mustStruct(t, `{`+chain+`, "properties": {"p": {"$ref": "#/$defs/L0"}}}`))
		v := got.GetFields()["properties"].GetStructValue().GetFields()["p"]
		for i := 0; i < maxSchemaRefDepth; i++ {
			v = v.GetStructValue().GetFields()["properties"].GetStructValue().GetFields()["next"]
		}
		if b, _ := json.Marshal(v); string(b) != `{"type":"object"}` {
			t.Errorf("level %d = %s, want the permissive cut", maxSchemaRefDepth, b)
		}
		if b, _ := json.Marshal(got); bytes.Contains(b, []byte(`"$ref"`)) || bytes.Contains(b, []byte(`"$defs"`)) {
			t.Errorf("a $ref or $defs survived: %s", b)
		}
	})
}

func mustStruct(t *testing.T, s string) *structpb.Struct {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	out, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
