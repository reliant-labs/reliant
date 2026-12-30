package forgeconv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
)

const billingProto = `syntax = "proto3";

package billing.v1;

service BillingService {
  // Refunds an order in full and emails the customer a receipt.
  rpc RefundOrder(RefundOrderRequest) returns (RefundOrderResponse);
  rpc CloseAccount(CloseAccountRequest) returns (RefundOrderResponse);
  // Streams refunds as they settle.
  rpc WatchRefunds(CloseAccountRequest) returns (stream RefundOrderResponse);
  // Lists invoices; not an action.
  rpc ListInvoices(CloseAccountRequest) returns (RefundOrderResponse);
}

message RefundOrderRequest {
  // The order to refund.
  string order_id = 1;
  // A note for the receipt.
  string note = 2;
  // Who asked for the refund.
  string requested_by = 3;
  // An optional coupon to issue.
  optional string coupon = 4;
}

message RefundOrderResponse {}

message CloseAccountRequest {
  string account_id = 1;
}
`

const billingFile = "services/billing/v1/billing.proto"

const billingMigration = `CREATE TABLE orders (
  id uuid PRIMARY KEY,
  total_cents bigint NOT NULL
);
`

// lintAdmin lints billingProto against a descriptor recording services and,
// when migration is not "", a db/migrations/ holding it.
func lintAdmin(t *testing.T, migration string, services ...codegen.ServiceDef) []Finding {
	t.Helper()
	dir := t.TempDir()
	pdir := filepath.Join(dir, "proto", "services", "billing", "v1")
	must(t, mkdirAllImpl(pdir))
	must(t, writeFile(filepath.Join(pdir, "billing.proto"), billingProto))
	if migration != "" {
		mdir := filepath.Join(dir, "db", "migrations")
		must(t, mkdirAllImpl(mdir))
		must(t, writeFile(filepath.Join(mdir, "20260101000000_orders.up.sql"), migration))
	}
	b, err := json.Marshal(codegen.ForgeDescriptor{Services: services})
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(dir, "gen", "forge_descriptor"), 0o755))
	must(t, writeFile(filepath.Join(dir, "gen", "forge_descriptor", "fixture.json"), string(b)))
	res, err := LintProtoTree(filepath.Join(dir, "proto"))
	if err != nil {
		t.Fatalf("LintProtoTree: %v", err)
	}
	var out []Finding
	for _, r := range []string{ruleAdminDescribed, ruleAdminRoles, ruleAdminShape, ruleAdminSubject, ruleAdminRowSubject} {
		out = append(out, findingsForRule(res.Findings, r)...)
	}
	return out
}

func billingMethod(name, in, desc string, admin *codegen.MethodAdmin, mutating bool) codegen.Method {
	return codegen.Method{Name: name, InputType: in, InputTypeFQ: "billing.v1." + in, InputProtoFile: billingFile,
		Description: desc, Admin: admin, Activity: &codegen.MethodActivity{Mutating: mutating}}
}

func billingService(fields []codegen.SchemaFieldDef, methods ...codegen.Method) codegen.ServiceDef {
	return codegen.ServiceDef{Name: "BillingService", Package: "billing.v1", ProtoFile: billingFile, Methods: methods,
		Schemas: map[string][]codegen.SchemaFieldDef{"billing.v1.RefundOrderRequest": fields}}
}

// refundFields is RefundOrderRequest with good form options: order_id from
// the row and hidden, coupon hidden but optional.
func refundFields() []codegen.SchemaFieldDef {
	return []codegen.SchemaFieldDef{
		{Name: "order_id", Kind: "string", Admin: &codegen.AdminFieldDef{JSONName: "orderId", FromRow: "id", Hidden: true}},
		{Name: "note", Kind: "string"},
		{Name: "requested_by", Kind: "string"},
		{Name: "coupon", Kind: "string", Optional: true, Admin: &codegen.AdminFieldDef{JSONName: "coupon", Hidden: true}},
	}
}

const refundDesc = "Refunds an order in full and emails the customer a receipt."

// A well-declared action yields nothing, and an rpc without admin is never
// judged.
func TestAdminRules_CleanAction(t *testing.T) {
	got := lintAdmin(t, billingMigration, billingService(refundFields(),
		billingMethod("RefundOrder", "RefundOrderRequest", refundDesc,
			&codegen.MethodAdmin{Roles: []string{"billing", "support_lead"}, Subject: "orders", BulkMaxRows: 10}, true),
		billingMethod("ListInvoices", "CloseAccountRequest", "", nil, false),
	))
	if len(got) != 0 {
		t.Fatalf("findings on a clean action: %+v", got)
	}
}

func TestAdminDescribed(t *testing.T) {
	got := byRule(lintAdmin(t, "", billingService(nil,
		billingMethod("CloseAccount", "CloseAccountRequest", "", &codegen.MethodAdmin{Roles: []string{"support"}}, true),
	)))[ruleAdminDescribed]
	if len(got) != 2 {
		t.Fatalf("described findings = %+v, want the missing rpc comment and the uncommented account_id", got)
	}
	for _, f := range got {
		if f.Line != 8 || f.File != filepath.FromSlash(billingFile) || f.Severity != SeverityError {
			t.Errorf("finding %+v: want an error on line 8 of %s", f, billingFile)
		}
	}
	if !strings.Contains(got[0].Message+got[1].Message, "has no leading comment") || !strings.Contains(got[0].Message+got[1].Message, "account_id have no comment") {
		t.Errorf("messages = %q / %q", got[0].Message, got[1].Message)
	}
}

func TestAdminRoles(t *testing.T) {
	for name, tc := range map[string]struct {
		roles []string
		want  string
	}{
		"none":        {nil, "names no role"},
		"not snake":   {[]string{"Support", "billing", "on-call"}, `"Support", "on-call"`},
		"leading dig": {[]string{"1st_line"}, `"1st_line"`},
	} {
		t.Run(name, func(t *testing.T) {
			got := byRule(lintAdmin(t, "", billingService(refundFields(),
				billingMethod("RefundOrder", "RefundOrderRequest", refundDesc, &codegen.MethodAdmin{Roles: tc.roles}, true),
			)))[ruleAdminRoles]
			if len(got) != 1 || !strings.Contains(got[0].Message, tc.want) || got[0].Line != 7 {
				t.Fatalf("roles findings = %+v, want one on line 7 naming %s", got, tc.want)
			}
		})
	}
}

func TestAdminShape(t *testing.T) {
	fields := refundFields()
	fields[2].Admin = &codegen.AdminFieldDef{JSONName: "requestedBy", Hidden: true} // hidden, required, not from a row
	got := byRule(lintAdmin(t, "", billingService(fields,
		billingMethod("RefundOrder", "RefundOrderRequest", refundDesc,
			&codegen.MethodAdmin{Roles: []string{"billing"}, Reason: "optional", Dangerous: true, BulkMaxRows: 5000}, true),
		codegen.Method{Name: "WatchRefunds", InputType: "CloseAccountRequest", InputTypeFQ: "billing.v1.CloseAccountRequest",
			InputProtoFile: billingFile, ServerStreaming: true, Description: "Streams refunds as they settle.",
			Admin: &codegen.MethodAdmin{Roles: []string{"billing"}}},
	)))[ruleAdminShape]
	want := []string{
		"order_id takes from_row \"id\" but the action declares no subject",
		"requested_by is hidden but neither prefilled",
		"makes the reason optional, but the rpc mutates",
		"dangerous and bulk-runnable",
		"bulk_max_rows 5000 is outside 0..1000",
		"WatchRefunds is streaming",
	}
	var msgs []string
	for _, f := range got {
		msgs = append(msgs, f.Message)
	}
	all := strings.Join(msgs, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("shape findings lack %q:\n%s", w, all)
		}
	}
	if len(got) != len(want) {
		t.Errorf("shape findings = %d, want %d:\n%s", len(got), len(want), all)
	}
	if strings.Contains(all, "coupon") {
		t.Errorf("a hidden optional field was flagged:\n%s", all)
	}

	// An optional reason on a read is fine.
	got = byRule(lintAdmin(t, "", billingService(refundFields()[1:],
		billingMethod("RefundOrder", "RefundOrderRequest", refundDesc, &codegen.MethodAdmin{Roles: []string{"billing"}, Reason: "optional"}, false),
	)))[ruleAdminShape]
	if len(got) != 0 {
		t.Errorf("an optional reason on a read: %+v", got)
	}
}

func TestAdminSubject(t *testing.T) {
	fields := refundFields()
	fields[1].Admin = &codegen.AdminFieldDef{JSONName: "note", FromRow: "memo"}
	action := func(subject string) codegen.ServiceDef {
		return billingService(fields, billingMethod("RefundOrder", "RefundOrderRequest", refundDesc,
			&codegen.MethodAdmin{Roles: []string{"billing"}, Subject: subject}, true))
	}

	got := byRule(lintAdmin(t, billingMigration, action("invoices")))[ruleAdminSubject]
	if len(got) != 1 || !strings.Contains(got[0].Message, `subject "invoices", but no migration creates that table`) {
		t.Fatalf("unknown table: %+v", got)
	}
	got = byRule(lintAdmin(t, billingMigration, action("orders")))[ruleAdminSubject]
	if len(got) != 1 || !strings.Contains(got[0].Message, `note takes from_row "memo", but table orders has no such column`) {
		t.Fatalf("unknown column: %+v", got)
	}
	// No migrations: nothing to judge against, so nothing is said.
	if got := byRule(lintAdmin(t, "", action("invoices")))[ruleAdminSubject]; len(got) != 0 {
		t.Fatalf("no migrations: %+v", got)
	}
}

// A source declaring admin while the descriptor records none predates the
// option: one finding asks for a regenerate.
func TestAdminStaleDescriptor(t *testing.T) {
	dir := t.TempDir()
	pdir := filepath.Join(dir, "proto", "services", "billing", "v1")
	must(t, mkdirAllImpl(pdir))
	src := strings.Replace(billingProto, "rpc CloseAccount(CloseAccountRequest) returns (RefundOrderResponse);",
		"rpc CloseAccount(CloseAccountRequest) returns (RefundOrderResponse) {\n    option (forge.v1.method) = {admin: {roles: [\"support\"]}};\n  }", 1)
	must(t, writeFile(filepath.Join(pdir, "billing.proto"), src))
	b, err := json.Marshal(codegen.ForgeDescriptor{Services: []codegen.ServiceDef{billingService(nil, billingMethod("CloseAccount", "CloseAccountRequest", "", nil, true))}})
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(dir, "gen", "forge_descriptor"), 0o755))
	must(t, writeFile(filepath.Join(dir, "gen", "forge_descriptor", "fixture.json"), string(b)))
	res, err := LintProtoTree(filepath.Join(dir, "proto"))
	must(t, err)
	got := findingsForRule(res.Findings, ruleAdminShape)
	if len(got) != 1 || !strings.Contains(got[0].Message, "predates admin action declarations") {
		t.Fatalf("stale descriptor findings = %+v", got)
	}
}

// rowSubjectService is BillingService with RefundOrder (subject orders)
// returning RefundOrderResponse, whose fields are resp, and a Batch message
// it reaches holding batch; the request's are req.
func rowSubjectService(req, resp, batch []codegen.SchemaFieldDef) codegen.ServiceDef {
	m := billingMethod("RefundOrder", "RefundOrderRequest", refundDesc, &codegen.MethodAdmin{Roles: []string{"billing"}, Subject: "orders"}, true)
	m.OutputType, m.OutputTypeFQ = "RefundOrderResponse", "billing.v1.RefundOrderResponse"
	svc := billingService(append(refundFields(), req...), m)
	svc.Schemas["billing.v1.RefundOrderResponse"] = resp
	svc.Schemas["billing.v1.Batch"] = batch
	return svc
}

func TestAdminRowSubject(t *testing.T) {
	rows := func(name, subject string) codegen.SchemaFieldDef {
		return codegen.SchemaFieldDef{Name: name, Kind: "message", TypeName: "billing.v1.Order", Repeated: true,
			Admin: &codegen.AdminFieldDef{JSONName: name, RowSubject: subject}}
	}
	batch := codegen.SchemaFieldDef{Name: "batch", Kind: "message", TypeName: "billing.v1.Batch"}
	for name, tc := range map[string]struct {
		req, resp, batch []codegen.SchemaFieldDef
		want             []string
	}{
		"a list of a declared subject": {resp: []codegen.SchemaFieldDef{rows("orders", "orders")}},
		"nested, declared":             {resp: []codegen.SchemaFieldDef{batch}, batch: []codegen.SchemaFieldDef{rows("orders", "orders")}},
		"no action declares the subject": {resp: []codegen.SchemaFieldDef{rows("daemons", "daemons")},
			want: []string{`response field billing.v1.RefundOrderResponse.daemons declares row_subject "daemons", but no admin action declares subject "daemons"`}},
		"nested, undeclared": {resp: []codegen.SchemaFieldDef{batch}, batch: []codegen.SchemaFieldDef{rows("daemons", "daemons")},
			want: []string{`billing.v1.Batch.daemons declares row_subject "daemons", but no admin action`}},
		"map value, undeclared": {resp: []codegen.SchemaFieldDef{{Name: "batches", Kind: "map", MapValueKind: "message", MapValueTypeName: ".billing.v1.Batch"}},
			batch: []codegen.SchemaFieldDef{rows("daemons", "daemons")},
			want:  []string{`billing.v1.Batch.daemons declares row_subject "daemons", but no admin action`}},
		"map value, scalar annotation": {resp: []codegen.SchemaFieldDef{{Name: "batches", Kind: "map", MapValueKind: "message", MapValueTypeName: "billing.v1.Batch"}},
			batch: []codegen.SchemaFieldDef{{Name: "id", Kind: "string", Admin: &codegen.AdminFieldDef{RowSubject: "orders"}}},
			want:  []string{`response field billing.v1.Batch.id declares row_subject "orders" but is not a repeated message`}},
		"not repeated": {resp: []codegen.SchemaFieldDef{{Name: "order", Kind: "message", TypeName: "billing.v1.Order", Admin: &codegen.AdminFieldDef{RowSubject: "orders"}}},
			want: []string{"is not a repeated message, so it has no rows"}},
		"a repeated scalar": {resp: []codegen.SchemaFieldDef{{Name: "ids", Kind: "string", Repeated: true, Admin: &codegen.AdminFieldDef{RowSubject: "orders"}}},
			want: []string{"response field billing.v1.RefundOrderResponse.ids declares row_subject \"orders\" but is not a repeated message"}},
		"on a request field": {req: []codegen.SchemaFieldDef{{Name: "lines", Kind: "message", Repeated: true, Admin: &codegen.AdminFieldDef{RowSubject: "orders"}}},
			want: []string{"request field lines declares row_subject \"orders\", which only a repeated message field of a response can carry"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := byRule(lintAdmin(t, billingMigration, rowSubjectService(tc.req, tc.resp, tc.batch)))[ruleAdminRowSubject]
			if len(got) != len(tc.want) {
				t.Fatalf("row-subject findings = %+v, want %d", got, len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i].Message, w) || got[i].Line != 7 || got[i].Severity != SeverityError {
					t.Errorf("finding %+v: want an error on RefundOrder's line 7 containing %q", got[i], w)
				}
			}
		})
	}
}

// A message two actions return is judged once.
func TestAdminRowSubjectReportsAMessageOnce(t *testing.T) {
	svc := rowSubjectService(nil, []codegen.SchemaFieldDef{{Name: "daemons", Kind: "message", TypeName: "billing.v1.D", Repeated: true,
		Admin: &codegen.AdminFieldDef{RowSubject: "daemons"}}}, nil)
	second := svc.Methods[0]
	second.Name, second.InputType, second.InputTypeFQ = "CloseAccount", "CloseAccountRequest", "billing.v1.CloseAccountRequest"
	svc.Methods = append(svc.Methods, second)
	if got := byRule(lintAdmin(t, billingMigration, svc))[ruleAdminRowSubject]; len(got) != 1 {
		t.Errorf("findings = %+v, want one", got)
	}
}
