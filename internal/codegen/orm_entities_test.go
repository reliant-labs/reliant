package codegen

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/schemadef"
)

// These pin the data layer's entity set (BuildORMEntities): every applied
// table, independent of CRUD rpcs. reliant's P5b spike (F12.1) found that
// a project whose CRUD-named rpcs are all `// forge:custom`, and whose
// tables mostly have no rpc at all, got ZERO entities from `forge
// generate` — the store was gated on the wire.

func pkTable(name string, pk ...string) schemadef.Table {
	t := schemadef.Table{Name: name, PKCols: pk}
	for _, c := range pk {
		t.Columns = append(t.Columns, schemadef.Column{Name: c, Type: schemadef.CanonicalType("string"), IsPK: true, NotNull: true})
	}
	t.Columns = append(t.Columns, schemadef.Column{Name: "body", Type: schemadef.CanonicalType("string")})
	return t
}

func entityNames(es []EntityDef) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name+"="+e.TableName)
	}
	return out
}

func TestORMEntities_EveryTableIndependentOfRPCs(t *testing.T) {
	tables := []schemadef.Table{
		taskTable(),                             // every CRUD rpc forge:custom
		pkTable("message_content_blocks", "id"), // no rpc at all
		pkTable("api_keys", "id"),
	}
	allCustom := taskService("CreateTask", "GetTask", "UpdateTask", "DeleteTask", "ListTasks")

	if crud := entitiesForTables(tables, []ServiceDef{allCustom}); len(crud) != 0 {
		t.Fatalf("CRUD wiring must still key on CRUD rpcs; got %v", entityNames(crud))
	}
	got, notes, err := ormEntitiesForTables(tables, []ServiceDef{allCustom})
	if err != nil {
		t.Fatal(err)
	}
	want := "ApiKey=api_keys,MessageContentBlock=message_content_blocks,Task=tasks"
	if s := strings.Join(entityNames(got), ","); s != want {
		t.Errorf("ORM entities = %s, want %s", s, want)
	}
	if len(notes) != 0 {
		t.Errorf("unexpected notes: %v", notes)
	}
}

// A table the CRUD join claims keeps the join's entity — its wire name and
// its wire fields (forge:secret rides on them) — so the store and the CRUD
// wiring compiled against it agree.
func TestORMEntities_CRUDJoinedTableKeepsItsWireEntity(t *testing.T) {
	people := pkTable("people", "id")
	svc := ServiceDef{Name: "PersonService", Package: "app.v1", Methods: []Method{{Name: "GetPerson"}},
		Messages: map[string][]MessageFieldDef{"Person": {{Name: "id", ProtoType: "string"}}}}
	got, _, err := ormEntitiesForTables([]schemadef.Table{people}, []ServiceDef{svc})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "Person" || len(got[0].Fields) != 1 {
		t.Fatalf("got %+v, want the CRUD join's Person entity with its wire field", got)
	}
}

func TestORMEntities_OptOutsAndUnkeyedTables(t *testing.T) {
	optedOut := pkTable("goose_db_version", "id")
	optedOut.Comment = "owned by goose — forge:no-entity"
	tables := []schemadef.Table{
		optedOut,
		pkTable("message_order_counters", "chat_id", "kind"),
		{Name: "audit_events", Columns: []schemadef.Column{{Name: "body", Type: schemadef.CanonicalType("string")}}},
		pkTable("threads", "id"),
	}
	got, notes, err := ormEntitiesForTables(tables, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A composite key projects (its store takes the whole key, F12.3); a
	// table with no key at all, and an opted-out one, do not.
	if s := strings.Join(entityNames(got), ","); s != "MessageOrderCounter=message_order_counters,Thread=threads" {
		t.Errorf("ORM entities = %s, want MessageOrderCounter and Thread", s)
	}
	for _, e := range got {
		if e.TableName == "message_order_counters" && e.PkField != "" {
			t.Errorf("a composite key must not name one of its columns as THE key: PkField = %q", e.PkField)
		}
	}
	joined := strings.Join(notes, "\n")
	for _, want := range []string{"audit_events has no primary key"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes do not say %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "goose_db_version") {
		t.Errorf("an opted-out table is not a gap worth a note:\n%s", joined)
	}
}

// forge:no-entity removes the table from the CRUD join as well: CRUD wiring
// over a store that is not generated could not compile.
func TestORMEntities_NoEntityAlsoLeavesTheCRUDJoin(t *testing.T) {
	tasks := taskTable()
	tasks.Comment = "forge:no-entity"
	if got := entitiesForTables([]schemadef.Table{tasks}, []ServiceDef{taskService()}); len(got) != 0 {
		t.Fatalf("a forge:no-entity table must not be a CRUD entity; got %v", entityNames(got))
	}
}

func TestORMEntities_TwoTablesOneNameIsAnError(t *testing.T) {
	_, _, err := ormEntitiesForTables([]schemadef.Table{pkTable("person", "id"), pkTable("persons", "id")}, nil)
	if err == nil || !strings.Contains(err.Error(), "person and persons both project to the entity Person") {
		t.Fatalf("err = %v", err)
	}
	// The error is the whole fix: both per-table markers that resolve it.
	for _, want := range []string{"COMMENT ON TABLE persons IS 'forge:entity-name=<Name>'", "COMMENT ON TABLE person IS 'forge:no-entity'"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("collision error should offer %q:\n%v", want, err)
		}
	}
}

func TestTableEntityName(t *testing.T) {
	for table, want := range map[string]string{
		"message_content_blocks":    "MessageContentBlock",
		"api_keys":                  "ApiKey",
		"provider_backoff":          "ProviderBackoff",
		"daemon_attachment":         "DaemonAttachment",
		"integration_access":        "IntegrationAccess",
		"statuses":                  "Status",
		"background_process_output": "BackgroundProcessOutput",
	} {
		if got := TableEntityName(schemadef.Table{Name: table}); got != want {
			t.Errorf("TableEntityName(%q) = %q, want %q", table, got, want)
		}
	}
}

// Singular-named tables (reliant P5b, F12.4): `daemon_attachment`,
// `provider_backoff`, `connector_audit_log`. The CRUD join looked only for
// Pluralize(snake(message)) — `daemon_attachments` — so a `GetDaemonAttachment`
// over the real table found nothing and silently became a stub.
func TestEntities_SingularTableMatchesItsEntity(t *testing.T) {
	svc := ServiceDef{Name: "DaemonService", Package: "app.v1",
		Methods:  []Method{{Name: "GetDaemonAttachment"}, {Name: "ListProviderBackoffs"}},
		Messages: map[string][]MessageFieldDef{"DaemonAttachment": {{Name: "id", ProtoType: "string"}}, "ProviderBackoff": {{Name: "id", ProtoType: "string"}}}}
	tables := []schemadef.Table{pkTable("daemon_attachment", "id"), pkTable("provider_backoff", "id")}
	got := entitiesForTables(tables, []ServiceDef{svc})
	if s := strings.Join(entityNames(got), ","); s != "DaemonAttachment=daemon_attachment,ProviderBackoff=provider_backoff" {
		t.Fatalf("entities = %s", s)
	}
	if u := UnmatchedCRUDRPCs(tables, []ServiceDef{svc}); len(u) != 0 {
		t.Errorf("matched rpcs reported unmatched: %+v", u)
	}
}

// `forge:entity-name=<Name>` names the entity a table holds when its name
// derives to something else; the join and the store both follow it.
func TestEntities_DeclaredEntityName(t *testing.T) {
	legacy := pkTable("tbl_widget_v2", "id")
	legacy.Comment = "forge:entity-name=Widget"
	svc := ServiceDef{Name: "WidgetService", Package: "app.v1", Methods: []Method{{Name: "GetWidget"}},
		Messages: map[string][]MessageFieldDef{"Widget": {{Name: "id", ProtoType: "string"}}}}
	got := entitiesForTables([]schemadef.Table{legacy}, []ServiceDef{svc})
	if s := strings.Join(entityNames(got), ","); s != "Widget=tbl_widget_v2" {
		t.Fatalf("CRUD entities = %s, want Widget=tbl_widget_v2", s)
	}
	orm, _, err := ormEntitiesForTables([]schemadef.Table{legacy}, nil)
	if err != nil || len(orm) != 1 || orm[0].Name != "Widget" {
		t.Fatalf("ORM entities = %v, %v; want Widget (the declared name, with no rpc at all)", entityNames(orm), err)
	}
}

// A CRUD-named rpc with a wire message and no table is named, with every
// table it looked for — never stubbed in silence. One with no wire message,
// a forge:custom one, and one on an unmanaged service are not listed.
func TestUnmatchedCRUDRPCs(t *testing.T) {
	svc := ServiceDef{Name: "DaemonService", Package: "app.v1",
		Methods: []Method{
			{Name: "GetDaemonAttachment"},
			{Name: "ListSecrets"}, // no Secret message: the name is no evidence of an entity
			{Name: "GetWidget", Custom: true},
		},
		Messages: map[string][]MessageFieldDef{"DaemonAttachment": {{Name: "id"}}, "Widget": {{Name: "id"}}}}
	unmanaged := svc
	unmanaged.Name, unmanaged.Unmanaged = "LegacyService", true

	got := UnmatchedCRUDRPCs([]schemadef.Table{pkTable("daemons", "id")}, []ServiceDef{svc, unmanaged})
	if len(got) != 1 || got[0].RPC != "GetDaemonAttachment" {
		t.Fatalf("unmatched = %+v, want exactly DaemonService.GetDaemonAttachment", got)
	}
	msg := UnmatchedCRUDRPCsError(got).Error()
	for _, want := range []string{
		"DaemonService.GetDaemonAttachment: entity DaemonAttachment, no table daemon_attachments or daemon_attachment",
		"forge:entity-name=<Entity>",
		"// forge:custom",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal does not say %q:\n%s", want, msg)
		}
	}
	if UnmatchedCRUDRPCsError(nil) != nil {
		t.Error("no unmatched rpcs must be no error")
	}
}

// The raw-proto reading (forge scaffold's pre-flight) reaches the same
// answer from source, before any descriptor exists: a table this run
// births counts, as does a `forge:entity-name` one, and forge:custom,
// streaming and unmanaged-service rpcs are not CRUD.
func TestRawUnmatchedCRUDRPCs(t *testing.T) {
	dir := t.TempDir()
	src := `syntax = "proto3";
package app.v1;

service ChannelsService {
  rpc ListDueReads(ListDueReadsRequest) returns (ListDueReadsResponse);
  // forge:custom
  rpc GetDueRead(GetDueReadRequest) returns (GetDueReadResponse);
  rpc ListChannels(ListChannelsRequest) returns (ListChannelsResponse);
  rpc GetAttachment(GetAttachmentRequest) returns (GetAttachmentResponse);
  rpc TailDueRead(TailDueReadRequest) returns (stream DueRead);
  rpc ListSecrets(ListSecretsRequest) returns (ListSecretsResponse);
}

// forge:unmanaged
service LegacyService {
  rpc GetDueRead(GetDueReadRequest) returns (GetDueReadResponse);
}

message DueRead { string channel = 1; }
// forge:entity
message Channel { string id = 1; }
message Attachment { string id = 1; }
`
	if err := os.WriteFile(filepath.Join(dir, "channels.proto"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanRawProtoDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tables := []schemadef.Table{{Name: "daemon_files", Comment: "forge:entity-name=Attachment"}}

	got := RawUnmatchedCRUDRPCs(tables, []string{"channels"}, []*RawProtoScan{scan})
	if len(got) != 1 || got[0].Service != "ChannelsService" || got[0].RPC != "ListDueReads" || got[0].Entity != "DueRead" {
		t.Fatalf("unmatched = %+v, want exactly ChannelsService.ListDueReads (entity DueRead)", got)
	}
	if got[0].GoName != "ListDueReads" || strings.Join(got[0].Looked, ",") != "due_reads,due_read" {
		t.Errorf("unmatched = %+v, want GoName ListDueReads and looked-for tables due_reads, due_read", got[0])
	}
}

// Views are opt-in read-only entities (F12.7): `forge:entity` on the view,
// keyed by `key=<column>`, else `id`, else keyless; never a CRUD entity.
func TestORMEntities_OptedInViewsAreReadOnly(t *testing.T) {
	view := func(name, comment string, cols ...string) schemadef.Table {
		v := schemadef.Table{Name: name, Comment: comment, IsView: true}
		for _, c := range cols {
			v.Columns = append(v.Columns, schemadef.Column{Name: c, Type: schemadef.CanonicalType("string")})
		}
		return v
	}
	tables := []schemadef.Table{
		view("chats_with_activity", "forge:entity", "id", "title"),
		view("ledger_rows", "forge:entity key=entry_id", "entry_id", "amount"),
		view("totals", "forge:entity", "n"),
		view("report_rows", "a reporting view", "x"),
	}
	got, _, err := ormEntitiesForTables(tables, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(entityNames(got), ","); s != "ChatsWithActivity=chats_with_activity,LedgerRow=ledger_rows,Total=totals" {
		t.Fatalf("view entities = %s", s)
	}
	keys := map[string]string{}
	for _, e := range got {
		if !e.ReadOnly {
			t.Errorf("%s: a view entity must be ReadOnly", e.Name)
		}
		keys[e.Name] = e.PkField
	}
	if keys["ChatsWithActivity"] != "id" || keys["LedgerRow"] != "entry_id" || keys["Total"] != "" {
		t.Errorf("view keys = %v, want id / entry_id (declared) / none", keys)
	}
}

// CRUDEntityTables is the CRUD join's table set, not a match on rpc names:
// the first-boot seed is scoped by it, and a CRUD-NAMED rpc over a
// forge:no-entity table (Ranger's GetAssignment), over a composite key, or
// with no table at all names nothing.
func TestCRUDEntityTables_IsTheJoinNotTheRPCNames(t *testing.T) {
	jobs := pkTable("jobs", "id")
	assignments := pkTable("assignments", "job_id", "generation")
	assignments.Comment = "forge:no-entity"
	runs := pkTable("runs", "job_id", "seq") // composite key, not marked
	svc := ServiceDef{Name: "JobsService", Package: "app.v1",
		Methods: []Method{{Name: "ListJobs"}, {Name: "GetJob"}, {Name: "GetJobStatus"}, {Name: "GetAssignment"}, {Name: "ListGenerations"}, {Name: "GetRun"}},
		Messages: map[string][]MessageFieldDef{
			"Job": {{Name: "id", ProtoType: "string"}}, "Assignment": {{Name: "job_id", ProtoType: "string"}}, "Run": {{Name: "job_id", ProtoType: "string"}},
		}}
	got := CRUDEntityTables([]schemadef.Table{jobs, assignments, runs}, []ServiceDef{svc})
	if want := []string{"jobs"}; !reflect.DeepEqual(got, want) {
		t.Errorf("CRUDEntityTables = %v, want %v", got, want)
	}
	if got := CRUDEntityTables([]schemadef.Table{assignments}, nil); got == nil || len(got) != 0 {
		t.Errorf("no CRUD entity must be an EMPTY scope, not nil: %#v", got)
	}
}

// `machine_drives` projected to MachineDrife: every -ves was read as -fe.
func TestTableEntityName_VesPlural(t *testing.T) {
	for table, want := range map[string]string{
		"machine_drives": "MachineDrive",
		"price_curves":   "PriceCurve",
		"knives":         "Knife",
		"shelves":        "Shelf",
	} {
		if got := TableEntityName(schemadef.Table{Name: table}); got != want {
			t.Errorf("TableEntityName(%q) = %q, want %q", table, got, want)
		}
	}
}

// A project generated before the fix holds the misread name in its generated
// store and its own _repo_ext.go; an upgrade must not rename either.
func TestORMEntities_AMisreadNameInUseIsKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	seam := filepath.Join(dir, "internal", "db", "machine_drife_repo_ext.go")
	if err := os.WriteFile(seam, []byte("package db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tables := []schemadef.Table{pkTable("machine_drives", "id"), pkTable("price_curves", "id"), pkTable("users", "id")}
	project := func(services ...ServiceDef) (string, []string) {
		t.Helper()
		got, notes, err := ormEntitiesNamed(tables, services, keptEntityNames(dir, "internal/db", tables))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(entityNames(got), ","), notes
	}

	want := "MachineDrife=machine_drives,PriceCurve=price_curves,User=users"
	got, notes := project()
	if got != want {
		t.Errorf("entities = %s, want %s", got, want)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "COMMENT ON TABLE machine_drives IS 'forge:entity-name=MachineDrive'") {
		t.Errorf("notes = %q, want the one way to rename it", notes)
	}

	// A List rpc alone never joined the misread table; it must not start to.
	list := ServiceDef{
		Name: "DriveService", Package: "drives.v1", Methods: []Method{{Name: "ListMachineDrives"}},
		SchemaFiles: map[string]string{"drives.v1.MachineDrive": "drives.proto"},
	}
	if got, _ := project(list); got != want {
		t.Errorf("with a List rpc: entities = %s, want %s", got, want)
	}

	// The declaration renames it.
	tables[0].Comment = "forge:entity-name=MachineDrive"
	if got, notes := project(); got != "MachineDrive=machine_drives,PriceCurve=price_curves,User=users" || len(notes) != 0 {
		t.Errorf("declared: entities = %s, notes = %q", got, notes)
	}
}

// An existing List-only Cafe join must survive an upgrade even though the
// table's preferred singular is now Cave.
func TestORMEntities_ListKeepsExistingCRUDJoin(t *testing.T) {
	dir := t.TempDir()
	ormDir := filepath.Join(dir, "internal", "db")
	if err := os.MkdirAll(ormDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ormDir, "cafe_orm_gen.go"), []byte("package db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tables := []schemadef.Table{fixtureTable("caves", "id", "email")}
	svc := secretService("Cafe", []string{"ListCaves"}, secretFields("email")...)
	services := []ServiceDef{svc}
	kept := keptEntityNames(dir, "internal/db", tables)
	if kept["caves"] != "Cafe" {
		t.Fatalf("kept names = %v, want caves=Cafe", kept)
	}
	check := func(entities []EntityDef) {
		t.Helper()
		if got := strings.Join(entityNames(entities), ","); got != "Cafe=caves" {
			t.Fatalf("entities = %q, want Cafe=caves", got)
		}
		for _, f := range entities[0].Fields {
			if f.Name == "email" && f.Secret {
				return
			}
		}
		t.Fatal("Cafe lost its secret email wire field")
	}
	check(joinCRUDEntities(tables, services, kept, func(string) {}))
	entities, _, err := ormEntitiesNamed(tables, services, kept)
	if err != nil {
		t.Fatal(err)
	}
	check(entities)
}

// ListDrives names Drive, and ListCaves the entity forge itself births under
// that plural when the service declares a Cafe.
func TestEntities_ListJoinsAVesPlural(t *testing.T) {
	for _, tc := range []struct{ table, rpc, message string }{
		{"drives", "ListDrives", "Drive"},
		{"caves", "ListCaves", "Cafe"},
		{"knives", "ListKnives", "Knife"},
	} {
		svc := ServiceDef{
			Name: "S", Package: "s.v1",
			Methods:     []Method{{Name: tc.rpc}},
			SchemaFiles: map[string]string{"s.v1." + tc.message: "s.proto"},
		}
		got := entitiesForTables([]schemadef.Table{pkTable(tc.table, "id")}, []ServiceDef{svc})
		if s, want := strings.Join(entityNames(got), ","), tc.message+"="+tc.table; s != want {
			t.Errorf("%s: entities = %q, want %s", tc.rpc, s, want)
		}
	}
}
