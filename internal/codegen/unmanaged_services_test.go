package codegen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeDescriptorProject lays down the two files the service parsers read —
// go.mod and an UNSTAMPED gen/forge_descriptor/ (no proto tree to hash,
// so the staleness guard does not apply) — and returns the project dir.
func writeDescriptorProject(t *testing.T, services ...ServiceDef) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "gen"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(ForgeDescriptor{Services: services})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "gen", "forge_descriptor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gen", "forge_descriptor", "fixture.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func serviceNames(defs []ServiceDef) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// ParseServicesFromProtos is the funnel every service-scoped consumer reads
// (handler stubs, mocks, CRUD, composition, cmd subcommands, frontend hooks,
// audit, scaffold). An unmanaged service leaking through it is exactly the
// big-bang the marker exists to prevent, so the filter is pinned HERE rather
// than at each consumer — and the full set stays reachable by name.
func TestParseServices_UnmanagedLeftOutOfTheManagedSet(t *testing.T) {
	dir := writeDescriptorProject(t,
		ServiceDef{Name: "ChatService", Package: "app.v1", Methods: []Method{{Name: "SendMessage"}}, Unmanaged: true},
		ServiceDef{Name: "BillingService", Package: "app.v1", Methods: []Method{{Name: "GetInvoice"}}},
	)

	managed, err := ParseServicesFromProtos("", dir)
	if err != nil {
		t.Fatalf("ParseServicesFromProtos: %v", err)
	}
	if got := serviceNames(managed); len(got) != 1 || got[0] != "BillingService" {
		t.Fatalf("managed services = %v, want [BillingService]", got)
	}
	if managed[0].ModulePath != "example.com/app" {
		t.Errorf("managed service ModulePath = %q, want it set from go.mod", managed[0].ModulePath)
	}

	declared, err := ParseDeclaredServices(dir)
	if err != nil {
		t.Fatalf("ParseDeclaredServices: %v", err)
	}
	if got := serviceNames(declared); len(got) != 2 {
		t.Fatalf("declared services = %v, want both", got)
	}
	for _, d := range declared {
		if d.ModulePath != "example.com/app" {
			t.Errorf("%s: ModulePath = %q, want it set from go.mod", d.Name, d.ModulePath)
		}
	}
	if got := serviceNames(UnmanagedServices(declared)); len(got) != 1 || got[0] != "ChatService" {
		t.Errorf("UnmanagedServices = %v, want [ChatService]", got)
	}
}

// IntrospectComponents is what composition, mounts, cmd subcommands, the
// workloads declaration and the audit inventory are built from. An unmanaged
// service must not appear as a server component, or compose.go would wire a
// Mount for a handler package that does not exist.
func TestIntrospectComponents_SkipsUnmanagedServices(t *testing.T) {
	dir := writeDescriptorProject(t,
		ServiceDef{Name: "ChatService", Package: "app.v1", Unmanaged: true},
		ServiceDef{Name: "BillingService", Package: "app.v1"},
	)
	comps := IntrospectComponents(dir)
	if len(comps) != 1 || comps[0].Name != "billing" {
		t.Fatalf("components = %+v, want only billing", comps)
	}
}

func TestCommentMarksUnmanaged(t *testing.T) {
	cases := []struct {
		comment string
		want    bool
	}{
		{" forge:unmanaged\n", true},
		{" forge:unmanaged — handlers live in internal/grpc\n", true},
		{" ChatService streams messages.\n forge:unmanaged\n", true},
		{"forge:unmanaged", true},
		// Prose that merely mentions it mid-line is not the marker.
		{" See forge:unmanaged in the docs.\n", false},
		// A longer word that starts with it is not it.
		{" forge:unmanagedness\n", false},
		{" forge:unmanage\n", false},
		{"", false},
	}
	for _, c := range cases {
		if got := CommentMarksUnmanaged(c.comment); got != c.want {
			t.Errorf("CommentMarksUnmanaged(%q) = %v, want %v", c.comment, got, c.want)
		}
	}
}

// A misspelled forge:unmanaged leaves the service managed, and generate then
// scaffolds a stub per rpc — so near misses are caught, while the real
// marker, other known markers and unrelated tokens are not.
func TestUnmanagedMarkerNearMiss(t *testing.T) {
	cases := []struct {
		comment string
		want    string
	}{
		{" forge:unmanged\n", "forge:unmanged"},
		{" forge:unmanage\n", "forge:unmanage"},
		{" forge:un-managed\n", "forge:un-managed"},
		{" forge:unmanaged\n", ""},
		{" forge:mutation\n", ""},
		{" forge:entity is for messages\n", ""},
		{" see forge:lint-disable-next-line\n", ""},
		{" plain prose\n", ""},
	}
	for _, c := range cases {
		if got := UnmanagedMarkerNearMiss(c.comment); got != c.want {
			t.Errorf("UnmanagedMarkerNearMiss(%q) = %q, want %q", c.comment, got, c.want)
		}
	}
}

// The raw scanner reads the marker with the entity markers' placement rule
// (comment and blank lines may sit between it and `service X {`; any
// declaration in between drops it) and attributes each rpc to its service,
// which is how source-scanning passes — the list-filter lint, the scaffold
// sweep — tell an unmanaged service's rpcs apart.
func TestScanRawProto_UnmanagedServicesAndRPCAttribution(t *testing.T) {
	dir := t.TempDir()
	src := `syntax = "proto3";
package app.v1;

// forge:unmanaged — still served by internal/grpc.

// ChatService streams chat messages.
service ChatService {
  rpc ListChats(ListChatsRequest) returns (ListChatsResponse);
  rpc SendMessage(SendMessageRequest) returns (SendMessageResponse) {
    option idempotency_level = IDEMPOTENT;
  }
}

// forge:unmanaged
message NotAService {}

service BillingService { rpc ListInvoices(ListInvoicesRequest) returns (ListInvoicesResponse); }
`
	if err := os.WriteFile(filepath.Join(dir, "app.proto"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanRawProtoDir(dir)
	if err != nil {
		t.Fatalf("ScanRawProtoDir: %v", err)
	}
	if len(scan.Services) != 2 {
		t.Fatalf("services = %+v, want ChatService and BillingService", scan.Services)
	}
	if !scan.ServiceUnmanaged("ChatService") {
		t.Error("ChatService: the marker above it (across a blank line and a doc comment) was not read")
	}
	if scan.ServiceUnmanaged("BillingService") {
		t.Error("BillingService: a marker consumed by an intervening message must not carry over")
	}
	want := map[string]string{
		"ListChats":    "ChatService",
		"SendMessage":  "ChatService",
		"ListInvoices": "BillingService",
	}
	for _, rpc := range scan.RPCs {
		if want[rpc.Name] != rpc.Service {
			t.Errorf("rpc %s attributed to %q, want %q", rpc.Name, rpc.Service, want[rpc.Name])
		}
		delete(want, rpc.Name)
	}
	if len(want) != 0 {
		t.Errorf("rpcs not captured: %v", want)
	}
}

func scanUnmanagedSource(t *testing.T, src string) *RawProtoScan {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.proto"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanRawProtoDir(dir)
	if err != nil {
		t.Fatalf("ScanRawProtoDir: %v", err)
	}
	return scan
}

// `// forge:unmanaged <Service>` above `syntax` or `package` marks the named
// service, and only it, in the raw scanner — in every spelling and position a
// header comment can take, and alongside the form above the service itself.
func TestScanRawProto_HeaderUnmanagedMarker(t *testing.T) {
	const body = `
service ChatService {
  rpc ListChats(ListChatsRequest) returns (ListChatsResponse);
}

service BillingService { rpc ListInvoices(ListInvoicesRequest) returns (ListInvoicesResponse); }
`
	cases := []struct {
		name string
		head string
		want map[string]bool
	}{
		{"above syntax", "// forge:unmanaged ChatService — served by `app adapter`.\n\nsyntax = \"proto3\";\npackage app.v1;\n", map[string]bool{"ChatService": true}},
		{"above syntax, no blank line", "// forge:unmanaged ChatService\nsyntax = \"proto3\";\npackage app.v1;\n", map[string]bool{"ChatService": true}},
		{"above package", "syntax = \"proto3\";\n\n// forge:unmanaged BillingService — why.\npackage app.v1;\n", map[string]bool{"BillingService": true}},
		{"trailing on syntax", "syntax = \"proto3\"; // forge:unmanaged ChatService\npackage app.v1;\n", map[string]bool{"ChatService": true}},
		{"under syntax, blank line after", "syntax = \"proto3\";\n// forge:unmanaged ChatService\n\npackage app.v1;\n", map[string]bool{"ChatService": true}},
		{"several", "// forge:unmanaged ChatService — a.\n// forge:unmanaged BillingService — b.\nsyntax = \"proto3\";\npackage app.v1;\n", map[string]bool{"ChatService": true, "BillingService": true}},
		{"slashes and spacing", "//forge:unmanaged   ChatService\nsyntax = \"proto3\";\npackage app.v1;\n", map[string]bool{"ChatService": true}},
		{"prose naming no service", "// see forge:unmanaged on the service for details\nsyntax = \"proto3\";\npackage app.v1;\n", nil},
		{"lower-case word after the marker", "// forge:unmanaged is how a service is excluded\nsyntax = \"proto3\";\npackage app.v1;\n", nil},
		{"above an option does not count", "syntax = \"proto3\";\npackage app.v1;\n// forge:unmanaged ChatService\noption go_package = \"x\";\n", nil},
		{"the old form above the service", "syntax = \"proto3\";\npackage app.v1;\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			scan := scanUnmanagedSource(t, c.head+body)
			for _, name := range []string{"ChatService", "BillingService"} {
				if got := scan.ServiceUnmanaged(name); got != c.want[name] {
					t.Errorf("%s unmanaged = %v, want %v", name, got, c.want[name])
				}
			}
		})
	}

	t.Run("the attached form still works beside a header marker", func(t *testing.T) {
		scan := scanUnmanagedSource(t, "// forge:unmanaged ChatService\nsyntax = \"proto3\";\npackage app.v1;\n\n// forge:unmanaged\nservice BillingService { rpc ListInvoices(Req) returns (Resp); }\nservice ChatService { rpc ListChats(Req) returns (Resp); }\n")
		if !scan.ServiceUnmanaged("BillingService") || !scan.ServiceUnmanaged("ChatService") {
			t.Errorf("services = %+v, want both unmanaged", scan.Services)
		}
	})

	t.Run("the ledger keeps a marker that names nothing declared", func(t *testing.T) {
		scan := scanUnmanagedSource(t, "// forge:unmanaged RouterService\nsyntax = \"proto3\";\npackage app.v1;\n"+body)
		if len(scan.HeaderUnmanaged) != 1 || scan.HeaderUnmanaged[0].Service != "RouterService" || scan.HeaderUnmanaged[0].Site.Line != 1 {
			t.Errorf("HeaderUnmanaged = %+v, want one RouterService marker at line 1", scan.HeaderUnmanaged)
		}
		if scan.ServiceUnmanaged("ChatService") || scan.ServiceUnmanaged("BillingService") {
			t.Error("a marker naming another service must not mark these")
		}
	})
}

func TestHeaderUnmanagedMarkers(t *testing.T) {
	cases := []struct {
		comment string
		want    []string
	}{
		{" forge:unmanaged ChatService — why\n", []string{"ChatService"}},
		{"// forge:unmanaged ChatService", []string{"ChatService"}},
		{" forge:unmanaged\n", []string{""}},
		{" forge:unmanaged chat\n", []string{""}},
		{" forge:unmanaged-ish ChatService\n", nil},
		{" mentions forge:unmanaged ChatService mid-line\n", nil},
		{" forge:unmanaged A\n forge:unmanaged B\n", []string{"A", "B"}},
	}
	for _, c := range cases {
		got := HeaderUnmanagedMarkers(c.comment)
		if len(got) != len(c.want) {
			t.Errorf("HeaderUnmanagedMarkers(%q) = %q, want %q", c.comment, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("HeaderUnmanagedMarkers(%q) = %q, want %q", c.comment, got, c.want)
			}
		}
	}
}
