package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
)

// renderHooksFile renders data through the real hooks template.
func renderHooksFile(t *testing.T, data codegen.FrontendHookTemplateData) string {
	t.Helper()
	tmpl, err := parseHooksTemplate()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// TestReportImplementedFlips_NamesTheHandlerThatMoved pins the line that
// explains a hooks file rewritten with no proto change: the rpc's handler
// stopped (or started) being forge's unwired stub, which flips its
// `<service>Implemented` entry. Without it the rewrite was reported as
// generate being non-deterministic (control-plane#5760: AdminSuspendDaemon's
// entry turned true on the generate after its handler was written).
func TestReportImplementedFlips_NamesTheHandlerThatMoved(t *testing.T) {
	stubbed := codegenHookDataForStarterTest()
	stubbed.Methods[1].Unimplemented = true // CreateUser
	prev := renderHooksFile(t, stubbed)
	if got := parseImplementedTable(prev); len(got) != 2 || got["getUser"] != true || got["createUser"] != false {
		t.Fatalf("parseImplementedTable read %v off the rendered table, want getUser:true createUser:false", got)
	}

	const outRel = "frontends/web/src/hooks/user-service-hooks_gen.ts"
	written := codegenHookDataForStarterTest()
	var b bytes.Buffer
	reportImplementedFlips(&b, outRel, prev, written)
	want := "  ↻ " + outRel + ": userServiceImplemented.createUser is now true — CreateUser's handler no longer carries the unwired-stub marker\n"
	if b.String() != want {
		t.Errorf("written handler:\n got %q\nwant %q", b.String(), want)
	}

	b.Reset()
	reportImplementedFlips(&b, outRel, renderHooksFile(t, written), stubbed)
	if !strings.Contains(b.String(), "userServiceImplemented.createUser is now false — CreateUser's handler is forge's unwired stub again") ||
		strings.Count(b.String(), "\n") != 1 {
		t.Errorf("handler back to the stub, want one line naming createUser, got:\n%s", b.String())
	}

	b.Reset()
	reportImplementedFlips(&b, outRel, prev, stubbed)
	reportImplementedFlips(&b, outRel, "// a hooks file from before the table\n", written)
	if b.Len() != 0 {
		t.Errorf("nothing flipped, yet the run reported:\n%s", b.String())
	}
}
