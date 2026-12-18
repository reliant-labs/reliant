package codegen

import (
	"encoding/json"
	"flag"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/mergeproperty"
	"github.com/reliant-labs/forge/pkg/testkit"
)

var updateMCPToolsGolden = flag.Bool("update-mcp-tools-golden", false, "rewrite testdata/mcp_tools/mcp_tools_orders_gen.go.golden")

// mcpFixtureServices is testdata/mcp_tools/proto's OrdersService as the
// descriptor records it: ListOrders read-only, CancelOrder a served
// mutation, ShipOrder a mutation without mcp_mutating (absent).
func mcpFixtureServices() []ServiceDef {
	return []ServiceDef{{
		Name: "OrdersService", Package: "shop.v1", PkgName: "shopv1",
		GoPackage: "example.com/x/gen/services/shop/v1",
		ProtoFile: "services/shop/v1/shop.proto",
		Methods: []Method{
			{Name: "ListOrders", InputType: "ListOrdersRequest", OutputType: "ListOrdersResponse",
				InputTypeFQ: "shop.v1.ListOrdersRequest", OutputTypeFQ: "shop.v1.ListOrdersResponse",
				AuthRequired: true, NoSideEffects: true,
				Description: "ListOrders returns the caller's orders, newest first.",
				MCP:         &MethodMCP{OptIn: true}},
			{Name: "CancelOrder", InputType: "CancelOrderRequest", OutputType: "Empty",
				InputTypeFQ: "shop.v1.CancelOrderRequest", OutputTypeFQ: "google.protobuf.Empty",
				AuthRequired: true,
				Description:  "CancelOrder cancels one open order and refunds its payment.",
				MCP:          &MethodMCP{OptIn: true, Mutating: true, MutatingAck: true}},
			{Name: "ShipOrder", InputType: "CancelOrderRequest", OutputType: "Empty",
				InputTypeFQ: "shop.v1.CancelOrderRequest", OutputTypeFQ: "google.protobuf.Empty",
				AuthRequired: true, MCP: &MethodMCP{OptIn: true, Mutating: true}},
		},
	}}
}

func loadMCPFixtureDoc(t *testing.T) MCPSchemaDoc {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "mcp_tools", "mcp.jsonschema.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseMCPSchemaDoc(b)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// The rendered tool table, over the plugin's real output for a proto that
// exercises protojson's edge cases, is pinned byte for byte.
func TestRenderMCPToolsGolden(t *testing.T) {
	tools, err := MCPTools(mcpFixtureServices())
	if err != nil {
		t.Fatal(err)
	}
	files, err := RenderMCPTools(tools, loadMCPFixtureDoc(t), "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[MCPToolsGenPath] == nil {
		t.Fatalf("want the table and one service file, got %v", mcpFileNames(files))
	}
	got := files["pkg/middleware/mcp_tools_orders_gen.go"]
	golden := filepath.Join("testdata", "mcp_tools", "mcp_tools_orders_gen.go.golden")
	if *updateMCPToolsGolden {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update-mcp-tools-golden)", err)
	}
	if string(got) != string(want) {
		t.Errorf("rendered table differs from %s (run with -update-mcp-tools-golden):\n%s", golden, got)
	}
	if strings.Contains(string(got), "ship_order") {
		t.Error("a mutation without mcp_mutating is in the table")
	}
}

func TestRenderMCPToolsNoTools(t *testing.T) {
	files, err := RenderMCPTools(nil, MCPSchemaDoc{}, "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("RenderMCPTools(no tools) wrote %v, want only %s", mcpFileNames(files), MCPToolsGenPath)
	}
	got := string(files[MCPToolsGenPath])
	if !strings.Contains(got, "var mcpTools = []mcpkit.Tool{}") || strings.Contains(got, "connect\"") || strings.Contains(got, "encoding/json") {
		t.Fatalf("RenderMCPTools(no tools) is not an empty table:\n%s", got)
	}
}

// The table declaration names no service: it renders the same bytes whatever
// the project serves, which is what lets services opted in on two branches
// merge (TestMergeProperty_MCPTools).
func TestRenderMCPToolsTableNamesNoService(t *testing.T) {
	tools, err := MCPTools(mcpFixtureServices())
	if err != nil {
		t.Fatal(err)
	}
	served, err := RenderMCPTools(tools, loadMCPFixtureDoc(t), "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	empty, err := RenderMCPTools(nil, MCPSchemaDoc{}, "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	if string(served[MCPToolsGenPath]) != string(empty[MCPToolsGenPath]) {
		t.Errorf("%s depends on the served tools:\n%s", MCPToolsGenPath, served[MCPToolsGenPath])
	}
}

// Two services in different proto packages whose Go packages share a name
// (both `v1`) resolve to the same connect alias, v1connect. Each service's
// tools are in a file of their own, behind exactly the one import they name,
// so the aliases never meet in one file.
func TestRenderMCPToolsSharedPackageNameDoesNotCollide(t *testing.T) {
	svc := func(name, goPkg string) ServiceDef {
		return ServiceDef{
			Name: name, Package: "shop.v1", PkgName: "v1", GoPackage: goPkg,
			Methods: []Method{{Name: "ListOrders", InputTypeFQ: "shop.v1.ListOrdersRequest", OutputTypeFQ: "shop.v1.ListOrdersResponse",
				AuthRequired: true, NoSideEffects: true, MCP: &MethodMCP{OptIn: true}}},
		}
	}
	svcs := []ServiceDef{svc("OrdersService", "example.com/x/gen/orders/v1"), svc("BillingService", "example.com/x/gen/billing/v1")}
	tools, err := MCPTools(svcs)
	if err != nil {
		t.Fatal(err)
	}
	files, err := RenderMCPTools(tools, loadMCPFixtureDoc(t), "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"pkg/middleware/mcp_tools_orders_gen.go":  "example.com/x/gen/orders/v1/v1connect",
		"pkg/middleware/mcp_tools_billing_gen.go": "example.com/x/gen/billing/v1/v1connect",
	}
	if len(files) != len(want)+1 {
		t.Fatalf("got files %v, want the table plus %d service files", mcpFileNames(files), len(want))
	}
	for rel, path := range want {
		f, err := parser.ParseFile(token.NewFileSet(), rel, files[rel], parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v\n%s", rel, err, files[rel])
		}
		var connect []string
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); strings.HasSuffix(p, "connect") {
				connect = append(connect, p)
			}
		}
		if len(connect) != 1 || connect[0] != path {
			t.Errorf("%s imports connect packages %v, want only %s", rel, connect, path)
		}
		if !strings.Contains(string(files[rel]), "v1connect.") {
			t.Errorf("%s does not name its procedure through its import:\n%s", rel, files[rel])
		}
	}
}

func TestRenderMCPToolsRejectsServiceFileCollision(t *testing.T) {
	svcs := []ServiceDef{
		{Name: "OrdersService", Package: "a.v1", PkgName: "av1", GoPackage: "example.com/x/gen/a/v1",
			Methods: []Method{{Name: "ListOrders", InputTypeFQ: "shop.v1.ListOrdersRequest", OutputTypeFQ: "shop.v1.ListOrdersResponse",
				NoSideEffects: true, MCP: &MethodMCP{OptIn: true}}}},
		{Name: "OrdersService", Package: "b.v1", PkgName: "bv1", GoPackage: "example.com/x/gen/b/v1",
			Methods: []Method{{Name: "GetOrder", InputTypeFQ: "shop.v1.ListOrdersRequest", OutputTypeFQ: "shop.v1.ListOrdersResponse",
				NoSideEffects: true, MCP: &MethodMCP{OptIn: true}}}},
	}
	tools, err := MCPTools(svcs)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 {
		t.Fatalf("want both distinct tools accepted, got %d", len(tools))
	}
	files, err := RenderMCPTools(tools, loadMCPFixtureDoc(t), "example.com/x")
	if err == nil {
		t.Fatalf("want a service-file collision error, got files %v", mcpFileNames(files))
	}
	for _, want := range []string{"a.v1.OrdersService", "b.v1.OrdersService", "pkg/middleware/mcp_tools_orders_gen.go"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	if files != nil {
		t.Error("collision returned a partial generated table")
	}
}

// The merge invariant for the tool table: services opted in, changed and
// dropped on two branches merge with plain git into exactly what generate
// writes for both, including the shapes one aggregate file cannot merge (two
// services born between the same neighbours, each adding an import).
func TestMergeProperty_MCPTools(t *testing.T) {
	testkit.Slow(t, "execs git")
	doc := loadMCPFixtureDoc(t)
	svc := func(name string, rpcs ...string) ServiceDef {
		pkg := strings.ToLower(strings.TrimSuffix(name, "Service"))
		s := ServiceDef{Name: name, Package: pkg + ".v1", PkgName: pkg + "v1", GoPackage: "example.com/x/gen/services/" + pkg + "/v1",
			ProtoFile: "services/" + pkg + "/v1/" + pkg + ".proto"}
		for _, r := range rpcs {
			s.Methods = append(s.Methods, Method{Name: r, InputTypeFQ: "shop.v1.ListOrdersRequest", OutputTypeFQ: "shop.v1.ListOrdersResponse",
				AuthRequired: true, NoSideEffects: true, Description: r + " reads.", MCP: &MethodMCP{OptIn: true}})
		}
		return s
	}
	cases := map[string]map[string][]ServiceDef{
		"a tool added beside a service born": {
			"base":   {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders")},
			"ours":   {svc("AccountsService", "ListAccounts", "GetAccount"), svc("OrdersService", "ListOrders")},
			"theirs": {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders"), svc("WidgetsService", "ListWidgets")},
			"merged": {svc("AccountsService", "ListAccounts", "GetAccount"), svc("OrdersService", "ListOrders"), svc("WidgetsService", "ListWidgets")},
		},
		"two services born between the same neighbours": {
			"base":   {svc("AccountsService", "ListAccounts"), svc("WidgetsService", "ListWidgets")},
			"ours":   {svc("AccountsService", "ListAccounts"), svc("ProfilesService", "ListProfiles"), svc("WidgetsService", "ListWidgets")},
			"theirs": {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders"), svc("WidgetsService", "ListWidgets")},
			"merged": {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders"), svc("ProfilesService", "ListProfiles"), svc("WidgetsService", "ListWidgets")},
		},
		"the first service born on both branches": {
			"base":   nil,
			"ours":   {svc("AccountsService", "ListAccounts")},
			"theirs": {svc("OrdersService", "ListOrders")},
			"merged": {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders")},
		},
		"a service dropped beside one born": {
			"base":   {svc("AccountsService", "ListAccounts"), svc("OrdersService", "ListOrders")},
			"ours":   {svc("OrdersService", "ListOrders")},
			"theirs": {svc("AccountsService", "ListAccounts"), svc("EventsService", "ListEvents"), svc("OrdersService", "ListOrders")},
			"merged": {svc("EventsService", "ListEvents"), svc("OrdersService", "ListOrders")},
		},
	}
	for name, variants := range cases {
		t.Run(name, func(t *testing.T) {
			mergeproperty.AssertPlainMergeIsRenderTree(t, "pkg/middleware", func(dir, v string) {
				// As generate runs it: every file written and stamped, and a
				// file no longer written swept (the stale-codegen step), here
				// by writing the whole set afresh.
				if err := os.RemoveAll(filepath.Join(dir, "pkg", "middleware")); err != nil {
					t.Fatal(err)
				}
				tools, err := MCPTools(variants[v])
				if err != nil {
					t.Fatal(err)
				}
				files, err := RenderMCPTools(tools, doc, "example.com/x")
				if err != nil {
					t.Fatal(err)
				}
				for rel, b := range files {
					stamped, ok := checksums.Stamp(rel, b)
					if !ok {
						t.Fatalf("%s is not stampable", rel)
					}
					p := filepath.Join(dir, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, stamped, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}

func mcpFileNames(files map[string][]byte) []string {
	out := make([]string, 0, len(files))
	for rel := range files {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

// Each bundled schema stands alone: every $ref resolves inside its own
// $defs, and the protojson shapes survive (int64 as a string, enums by
// name, Timestamp/Duration as strings, maps, oneofs, buf.validate rules).
func TestMCPSchemaDocBundle(t *testing.T) {
	doc := loadMCPFixtureDoc(t)
	raw, err := doc.Bundle("shop.v1.ListOrdersRequest")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Type       string                     `json:"type"`
		Required   []string                   `json:"required"`
		Not        map[string]any             `json:"not"`
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Type != "object" || len(s.Required) != 1 || s.Required[0] != "id" || s.Not == nil {
		t.Errorf("root: type=%q required=%v not=%v", s.Type, s.Required, s.Not)
	}
	for _, r := range mcpRefs(mustDecode(t, raw), nil) {
		if _, ok := s.Defs[r]; !ok {
			t.Errorf("$ref %q does not resolve inside the bundled schema", r)
		}
	}
	for _, want := range []string{"shop.v1.Status", "shop.v1.Item", "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.Value"} {
		if _, ok := s.Defs[want]; !ok {
			t.Errorf("$defs lacks %s", want)
		}
	}
	if _, ok := s.Defs["shop.v1.ListOrdersResponse"]; ok {
		t.Error("$defs carries an unreachable definition")
	}
	checks := map[string]string{
		"big":      `"type":"string"`,
		"counts":   `"additionalProperties":{"format":"int64"`,
		"id":       `"minLength":3`,
		"cursor":   `"pattern":"^[a-z]*$"`,
		"pageSize": `"maximum":100`,
		"name":     `"type":"string"`,
	}
	for field, frag := range checks {
		if !strings.Contains(string(s.Properties[field]), frag) {
			t.Errorf("%s = %s, want it to contain %s", field, s.Properties[field], frag)
		}
	}
	if !strings.Contains(string(s.Defs["shop.v1.Status"]), `"STATUS_OPEN"`) {
		t.Errorf("enum not by name: %s", s.Defs["shop.v1.Status"])
	}

	if _, err := doc.Bundle("google.protobuf.Timestamp"); err == nil {
		t.Error("a non-object root must be refused")
	}
	if _, err := doc.Bundle("shop.v1.Nope"); err == nil {
		t.Error("an unknown message must be refused")
	}
}

func mustDecode(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
