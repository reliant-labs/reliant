//go:build e2e

package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2EWriteTwice is the gate for the scaffolded write-twice test: in a
// real project it compiles and skips beside the stub, passes over a handler
// that is safe to repeat, and fails over one that is not.
func TestE2EWriteTwice(t *testing.T) {
	for _, major := range []string{"v1", "v2"} {
		t.Run(major, func(t *testing.T) {
			t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
			forgeBin := buildforgeBinary(t)
			dir := t.TempDir()
			runCmd(t, dir, forgeBin, "project", "new", "twice", "--mod", "example.com/twice", "--service", "desk", "--connect", major)
			projectDir := filepath.Join(dir, "twice")
			addCorpusForgePkgReplace(t, projectDir)

			protoPath := filepath.Join(projectDir, "proto", "services", "desk", "v1", "desk.proto")
			proto := strings.Replace(readFileE2E(t, protoPath), "  // TODO: Add your RPC methods here.\n", `  rpc CloseTicket(CloseTicketRequest) returns (CloseTicketResponse) {
    option (forge.v1.method) = {idempotent: true};
  }
  rpc AddNote(AddNoteRequest) returns (AddNoteResponse);
`, 1) + `
message CloseTicketRequest { string id = 1; }
message CloseTicketResponse {}
message AddNoteRequest { string id = 1; }
message AddNoteResponse {}

// forge:entity
message Ticket { string id = 1; string name = 2; }
`
			writeFileE2E(t, protoPath, proto)
			runCmd(t, projectDir, forgeBin, "scaffold")

			deskDir := filepath.Join(projectDir, "internal", "handlers", "desk")
			assertPathNotExistsE2E(t, filepath.Join(deskDir, "handlers_write_twice_add_note_test.go"))
			assertPathNotExistsE2E(t, filepath.Join(deskDir, "handlers_write_twice_create_ticket_test.go"))
			testPath := filepath.Join(deskDir, "handlers_write_twice_close_ticket_test.go")

			goTest := func() (string, error) {
				cmd := exec.Command("go", "test", "-v", "-run", "^TestCloseTicket_WriteTwice$", "./internal/handlers/desk/")
				cmd.Dir = projectDir
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			if out, err := goTest(); err != nil || !strings.Contains(out, "--- SKIP: TestCloseTicket_WriteTwice") {
				t.Fatalf("beside the stub the test must skip (%v):\n%s", err, out)
			}

			// What the author does: a request, and the row it needs.
			src := readFileE2E(t, testPath)
			for old, repl := range map[string]string{
				"&pb.CloseTicketRequest{}":                    `&pb.CloseTicketRequest{Id: g.PK("tickets")}`,
				"\ttdd.WriteTwice(":                           "\tg := seedplan.SeedGraph(t, db, \"tickets\")\n\ttdd.WriteTwice(",
				"\t\"github.com/reliant-labs/forge/pkg/tdd\"": "\t\"github.com/reliant-labs/forge/pkg/seedplan\"\n\t\"github.com/reliant-labs/forge/pkg/tdd\"",
			} {
				if !strings.Contains(src, old) {
					t.Fatalf("the scaffolded test lacks %q:\n%s", old, src)
				}
				src = strings.Replace(src, old, repl, 1)
			}
			writeFileE2E(t, testPath, src)

			implement := func(query string) {
				sig, id, ret := "req *connect.Request[pb.CloseTicketRequest]) (*connect.Response[pb.CloseTicketResponse], error)", "req.Msg.GetId()", "connect.NewResponse(&pb.CloseTicketResponse{})"
				imports := "\t\"connectrpc.com/connect\"\n"
				if major == "v2" {
					sig, id, ret, imports = "req *pb.CloseTicketRequest) (*pb.CloseTicketResponse, error)", "req.GetId()", "&pb.CloseTicketResponse{}", ""
				}
				writeFileE2E(t, filepath.Join(deskDir, "rpc_close_ticket.go"), "package desk\n\nimport (\n\t\"context\"\n\n"+imports+
					"\tpb \"example.com/twice/gen/services/desk/v1\"\n)\n\nfunc (s *Service) CloseTicket(ctx context.Context, "+sig+" {\n"+
					"\tif _, err := s.deps.DB.Exec(ctx, `"+query+"`, "+id+"); err != nil {\n\t\treturn nil, err\n\t}\n\treturn "+ret+", nil\n}\n")
			}

			implement(`UPDATE tickets SET name = 'closed', updated_at = clock_timestamp() WHERE id = $1`)
			if out, err := goTest(); err != nil || !strings.Contains(out, "--- PASS: TestCloseTicket_WriteTwice") {
				t.Fatalf("a safe handler must pass (%v):\n%s", err, out)
			}

			implement(`INSERT INTO tickets (id, name, created_at, updated_at) SELECT gen_random_uuid()::text, name, now(), now() FROM tickets WHERE id = $1`)
			out, err := goTest()
			if err == nil || !strings.Contains(out, "call changed the database") || !strings.Contains(out, "tickets: 1 row(s) differ") {
				t.Fatalf("a handler that inserts a row per call must fail (%v):\n%s", err, out)
			}
		})
	}
}
