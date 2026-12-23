package codegen

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/mergeproperty"
	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/testkit"
)

var updateAdminActionsGolden = flag.Bool("update-admin-actions-golden", false, "rewrite testdata/admin_actions/golden/")

// adminFixtureServices is testdata/admin_actions/proto as the descriptor
// records it (TestStepAdminActions_EndToEnd in internal/cli proves the
// real extraction agrees): OrderService's RefundOrder (bulk, dry-run,
// idempotent, a from_row field, a labelled field, a redacted response field,
// a debug_redact one in a nested message and a list of order_lines rows), LookupCustomer (a read with
// an optional reason, user_callable, its own label) and ListOrders (no
// action); UserService's ResetMFA (impersonate, dangerous, an operator
// audience).
func adminFixtureServices() []ServiceDef {
	return []ServiceDef{
		{
			Name: "OrderService", Package: "orders.v1", PkgName: "ordersv1",
			GoPackage: "example.com/x/gen/services/orders/v1",
			ProtoFile: "services/orders/v1/orders.proto",
			Audience:  "user",
			Methods: []Method{
				{Name: "RefundOrder", InputType: "RefundOrderRequest", OutputType: "RefundOrderResponse",
					InputTypeFQ: "orders.v1.RefundOrderRequest", OutputTypeFQ: "orders.v1.RefundOrderResponse",
					AuthRequired: true, Activity: &MethodActivity{Mutating: true},
					Description: "Refunds an order in full or in part and emails the customer a receipt.",
					Admin: &MethodAdmin{Roles: []string{"billing", "support"}, Subject: "orders",
						Idempotent: true, DryRun: true, BulkMaxRows: 50}},
				{Name: "LookupCustomer", InputType: "LookupCustomerRequest", OutputType: "LookupCustomerResponse",
					InputTypeFQ: "orders.v1.LookupCustomerRequest", OutputTypeFQ: "orders.v1.LookupCustomerResponse",
					AuthRequired: true, NoSideEffects: true, Activity: &MethodActivity{},
					Description: "Finds a customer by email address, for support to look an account up.",
					Admin:       &MethodAdmin{Label: "Find customer", Roles: []string{"support"}, Reason: "optional", UserCallable: true}},
				{Name: "ListOrders", InputType: "ListOrdersRequest", OutputType: "ListOrdersResponse",
					InputTypeFQ: "orders.v1.ListOrdersRequest", OutputTypeFQ: "orders.v1.ListOrdersResponse",
					AuthRequired: true, NoSideEffects: true, Activity: &MethodActivity{},
					Description: "Lists orders; not an admin action."},
			},
			Schemas: map[string][]SchemaFieldDef{
				"orders.v1.Line": {
					{Name: "sku", Kind: "string"},
					{Name: "cost_cents", Kind: "int64", Redacted: true},
				},
				"orders.v1.RefundOrderRequest": {
					{Name: "order_id", Kind: "string", Admin: &AdminFieldDef{JSONName: "orderId", FromRow: "id", Hidden: true}},
					{Name: "amount_cents", Kind: "int64", Admin: &AdminFieldDef{JSONName: "amountCents", Label: "Amount (cents)"}},
					{Name: "note", Kind: "string"},
				},
				"orders.v1.RefundOrderResponse": {
					{Name: "refund_id", Kind: "string"},
					{Name: "card_last4", Kind: "string", Admin: &AdminFieldDef{JSONName: "cardLast4", Redact: true}},
					{Name: "lines", Kind: "message", TypeName: "orders.v1.Line", Repeated: true, Admin: &AdminFieldDef{JSONName: "lines", RowSubject: "order_lines"}},
				},
				"orders.v1.LookupCustomerRequest":  {{Name: "email", Kind: "string"}},
				"orders.v1.LookupCustomerResponse": {{Name: "customer_id", Kind: "string"}},
				"orders.v1.ListOrdersRequest":      {{Name: "page_size", Kind: "int32"}},
				"orders.v1.ListOrdersResponse":     {{Name: "order_ids", Kind: "string", Repeated: true}},
			},
		},
		{
			Name: "UserService", Package: "users.v1", PkgName: "usersv1",
			GoPackage: "example.com/x/gen/services/users/v1",
			ProtoFile: "services/users/v1/users.proto",
			Audience:  "operator",
			Methods: []Method{
				{Name: "ResetMFA", InputType: "ResetMFARequest", OutputType: "ResetMFAResponse",
					InputTypeFQ: "users.v1.ResetMFARequest", OutputTypeFQ: "users.v1.ResetMFAResponse",
					AuthRequired: true, Activity: &MethodActivity{Mutating: true},
					Description: "Removes a user's second factor so they can enroll a new device.",
					Admin:       &MethodAdmin{Roles: []string{"support"}, Subject: "users", Impersonate: true, Dangerous: true}},
			},
			Schemas: map[string][]SchemaFieldDef{
				"users.v1.ResetMFARequest":  {{Name: "user_id", Kind: "string", Admin: &AdminFieldDef{JSONName: "userId", FromRow: "id", Hidden: true}}},
				"users.v1.ResetMFAResponse": {},
			},
		},
	}
}

func loadAdminFixtureDoc(t *testing.T) MCPSchemaDoc {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "admin_actions", "admin.jsonschema.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseMCPSchemaDoc(b)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// adminGoldenDir is where the fixture's rendered manifest files are pinned.
func adminGoldenDir() string { return filepath.Join("testdata", "admin_actions", "golden") }

// The rendered manifest over the plugin's real schemas for the fixture is
// pinned byte for byte, one file per service, and every file Decodes.
func TestRenderAdminManifestsGolden(t *testing.T) {
	actions, err := AdminActions(adminFixtureServices())
	if err != nil {
		t.Fatal(err)
	}
	files, err := RenderAdminManifests(actions, loadAdminFixtureDoc(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"gen/forge_admin_actions/orders.v1.OrderService.json", "gen/forge_admin_actions/users.v1.UserService.json"}
	var got []string
	for rel := range files {
		got = append(got, rel)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", got, want)
	}
	for _, rel := range got {
		if _, err := adminaction.Decode(files[rel]); err != nil {
			t.Errorf("%s does not Decode: %v", rel, err)
		}
		golden := filepath.Join(adminGoldenDir(), filepath.Base(rel)+".golden")
		if *updateAdminActionsGolden {
			if err := os.MkdirAll(adminGoldenDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, files[rel], 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		b, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%v (run with -update-admin-actions-golden)", err)
		}
		if string(b) != string(files[rel]) {
			t.Errorf("%s differs from %s (run with -update-admin-actions-golden):\n%s", rel, golden, files[rel])
		}
	}
}

// What the manifest says of each fixture action: the declared policy with
// its defaults applied, the form options, and the redaction marks.
func TestBuildAdminManifest_AppliesDefaultsAndMarksRedaction(t *testing.T) {
	actions, err := AdminActions(adminFixtureServices())
	if err != nil {
		t.Fatal(err)
	}
	m, err := BuildAdminManifest(actions, loadAdminFixtureDoc(t))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]adminaction.Action{}
	var ids []string
	for _, a := range m.Actions {
		byID[a.ID] = a
		ids = append(ids, a.ID)
	}
	if want := "orders.v1.OrderService.LookupCustomer,orders.v1.OrderService.RefundOrder,users.v1.UserService.ResetMFA"; strings.Join(ids, ",") != want {
		t.Fatalf("actions = %v, want %s (sorted; ListOrders declares none)", ids, want)
	}

	refund := byID["orders.v1.OrderService.RefundOrder"]
	if refund.Procedure != "/orders.v1.OrderService/RefundOrder" || refund.Service != "orders.v1.OrderService" || refund.Audience != "user" {
		t.Errorf("refund identity = %q %q %q", refund.Procedure, refund.Service, refund.Audience)
	}
	if refund.Label != "Refund order" || refund.Confirm != adminaction.ConfirmClick || refund.Reason != adminaction.ReasonRequired {
		t.Errorf("refund defaults: label %q confirm %q reason %q", refund.Label, refund.Confirm, refund.Reason)
	}
	if !refund.Mutating || !refund.Idempotent || !refund.DryRun || refund.BulkMaxRows != 50 || refund.UserCallable {
		t.Errorf("refund policy = %+v", refund)
	}
	if len(refund.Fields) != 2 || refund.Fields[0] != (adminaction.Field{Name: "order_id", JSONName: "orderId", FromRow: "id", Hidden: true}) ||
		refund.Fields[1] != (adminaction.Field{Name: "amount_cents", JSONName: "amountCents", Label: "Amount (cents)"}) {
		t.Errorf("refund fields = %+v", refund.Fields)
	}
	var resp map[string]any
	if err := json.Unmarshal(refund.ResponseSchema, &resp); err != nil {
		t.Fatal(err)
	}
	props := resp["properties"].(map[string]any)
	if props["cardLast4"].(map[string]any)[adminaction.RedactKeyword] != true {
		t.Errorf("admin_field.redact field not marked: %v", props["cardLast4"])
	}
	if _, marked := props["refundId"].(map[string]any)[adminaction.RedactKeyword]; marked {
		t.Error("an unredacted field is marked")
	}
	line := resp["$defs"].(map[string]any)["orders.v1.Line"].(map[string]any)["properties"].(map[string]any)
	if line["costCents"].(map[string]any)[adminaction.RedactKeyword] != true {
		t.Errorf("debug_redact field in a nested message not marked: %v", line["costCents"])
	}
	if strings.Contains(string(refund.RequestSchema), adminaction.RedactKeyword) {
		t.Error("the request schema carries redaction marks")
	}
	if props["lines"].(map[string]any)[adminaction.RowSubjectKeyword] != "order_lines" {
		t.Errorf("row_subject list not marked: %v", props["lines"])
	}
	if _, marked := props["cardLast4"].(map[string]any)[adminaction.RowSubjectKeyword]; marked {
		t.Error("a field declaring no row_subject is marked")
	}

	lookup := byID["orders.v1.OrderService.LookupCustomer"]
	if lookup.Label != "Find customer" || lookup.Reason != adminaction.ReasonOptional || !lookup.UserCallable || lookup.Mutating || lookup.Fields != nil {
		t.Errorf("lookup = %+v", lookup)
	}

	reset := byID["users.v1.UserService.ResetMFA"]
	if reset.Label != "Reset MFA" || reset.Confirm != adminaction.ConfirmTyped || !reset.Dangerous || !reset.Impersonate || reset.Audience != "operator" {
		t.Errorf("reset = label %q confirm %q dangerous %v impersonate %v audience %q", reset.Label, reset.Confirm, reset.Dangerous, reset.Impersonate, reset.Audience)
	}
}

// An action on a streaming rpc, and a bulk bound past the ceiling, are
// refused, naming every defect; an rpc without admin is never an action.
func TestAdminActions_Refusals(t *testing.T) {
	svcs := adminFixtureServices()
	svcs[0].Methods[0].ServerStreaming = true
	svcs[1].Methods[0].ClientStreaming = true
	_, err := AdminActions(svcs)
	if err == nil || !strings.Contains(err.Error(), "orders.v1.OrderService.RefundOrder: (forge.v1.method).admin is set on a streaming rpc") ||
		!strings.Contains(err.Error(), "users.v1.UserService.ResetMFA: (forge.v1.method).admin is set on a streaming rpc") {
		t.Fatalf("AdminActions = %v, want both streaming rpcs refused", err)
	}

	for _, n := range []int32{-1, adminaction.MaxBulkRows + 1} {
		svcs = adminFixtureServices()
		svcs[0].Methods[0].Admin.BulkMaxRows = n
		if _, err := AdminActions(svcs); err == nil || !strings.Contains(err.Error(), "bulk_max_rows") {
			t.Errorf("bulk_max_rows %d: AdminActions = %v, want a refusal", n, err)
		}
	}

	svcs = adminFixtureServices()
	svcs[0].Methods[2].ServerStreaming = true // ListOrders declares no admin
	if _, err := AdminActions(svcs); err != nil {
		t.Errorf("a streaming rpc without admin was refused: %v", err)
	}
}

func TestAdminLabel(t *testing.T) {
	for in, want := range map[string]string{
		"RefundOrder":      "Refund order",
		"ResetMFA":         "Reset MFA",
		"Suspend":          "Suspend",
		"ReissueAPIKey":    "Reissue API key",
		"MergeTwoAccounts": "Merge two accounts",
	} {
		if got := AdminLabel(in); got != want {
			t.Errorf("AdminLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// Services whose actions are added, changed or dropped on two branches
// merge with plain git into what generate renders for the merged protos.
func TestMergeProperty_AdminActions(t *testing.T) {
	testkit.Slow(t, "execs git")
	doc := loadAdminFixtureDoc(t)
	refund := func() Method { return adminFixtureServices()[0].Methods[0] }
	svc := func(name string, rpcs ...string) ServiceDef {
		s := adminFixtureServices()[0]
		s.Name, s.Methods = name, nil
		for _, r := range rpcs {
			m := refund()
			m.Name = r
			s.Methods = append(s.Methods, m)
		}
		return s
	}
	cases := map[string]map[string][]ServiceDef{
		"an action added beside a service born": {
			"base":   {svc("AccountsService", "CloseAccount"), svc("OrdersService", "RefundOrder")},
			"ours":   {svc("AccountsService", "CloseAccount", "ReopenAccount"), svc("OrdersService", "RefundOrder")},
			"theirs": {svc("AccountsService", "CloseAccount"), svc("OrdersService", "RefundOrder"), svc("WidgetsService", "RecallWidget")},
			"merged": {svc("AccountsService", "CloseAccount", "ReopenAccount"), svc("OrdersService", "RefundOrder"), svc("WidgetsService", "RecallWidget")},
		},
		"two services born between the same neighbours": {
			"base":   {svc("AccountsService", "CloseAccount"), svc("WidgetsService", "RecallWidget")},
			"ours":   {svc("AccountsService", "CloseAccount"), svc("ProfilesService", "HideProfile"), svc("WidgetsService", "RecallWidget")},
			"theirs": {svc("AccountsService", "CloseAccount"), svc("OrdersService", "RefundOrder"), svc("WidgetsService", "RecallWidget")},
			"merged": {svc("AccountsService", "CloseAccount"), svc("OrdersService", "RefundOrder"), svc("ProfilesService", "HideProfile"), svc("WidgetsService", "RecallWidget")},
		},
		"a service's actions dropped beside one born": {
			"base":   {svc("AccountsService", "CloseAccount"), svc("OrdersService", "RefundOrder")},
			"ours":   {svc("OrdersService", "RefundOrder")},
			"theirs": {svc("AccountsService", "CloseAccount"), svc("EventsService", "ReplayEvent"), svc("OrdersService", "RefundOrder")},
			"merged": {svc("EventsService", "ReplayEvent"), svc("OrdersService", "RefundOrder")},
		},
	}
	for name, variants := range cases {
		t.Run(name, func(t *testing.T) {
			mergeproperty.AssertPlainMergeIsRenderTree(t, adminaction.ManifestDir, func(dir, v string) {
				if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(adminaction.ManifestDir))); err != nil {
					t.Fatal(err)
				}
				actions, err := AdminActions(variants[v])
				if err != nil {
					t.Fatal(err)
				}
				files, err := RenderAdminManifests(actions, doc)
				if err != nil {
					t.Fatal(err)
				}
				for rel, b := range files {
					full := filepath.Join(dir, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, b, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}
