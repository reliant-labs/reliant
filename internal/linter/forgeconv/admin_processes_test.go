package forgeconv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

// lintProcesses lints billingProto, recorded as declaring the RefundOrder
// action, in a project holding the given files (project-relative path →
// content), and returns the forgeconv-admin-processes findings.
func lintProcesses(t *testing.T, files map[string]string) []Finding {
	t.Helper()
	dir := t.TempDir()
	pdir := filepath.Join(dir, "proto", "services", "billing", "v1")
	must(t, mkdirAllImpl(pdir))
	must(t, writeFile(filepath.Join(pdir, "billing.proto"), billingProto))
	svc := billingService(refundFields(), billingMethod("RefundOrder", "RefundOrderRequest", refundDesc,
		&codegen.MethodAdmin{Roles: []string{"billing"}}, true))
	b, err := json.Marshal(codegen.ForgeDescriptor{Services: []codegen.ServiceDef{svc}})
	must(t, err)
	files["gen/forge_descriptor/fixture.json"] = string(b)
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, writeFile(p, content))
	}
	res, err := LintProtoTree(filepath.Join(dir, "proto"))
	if err != nil {
		t.Fatalf("LintProtoTree: %v", err)
	}
	return findingsForRule(res.Findings, ruleAdminProcesses)
}

func TestAdminProcesses(t *testing.T) {
	catalog := `{"schema":"` + servicecatalog.Schema + `"}`
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string // one substring per finding, in order
		line  int      // the first finding's line
		file  string   // the first finding's file
	}{
		"served": {
			files: map[string]string{adminserve.DeclaredPath: "processes:\n  - command: [admin-api]\n    services: [billing.v1.BillingService]\n"},
		},
		"roots, no declaration": {
			files: map[string]string{servicecatalog.GeneratedPath: catalog},
		},
		"neither": {
			want: []string{"services billing.v1.BillingService declare admin actions, but nothing says which process serves them"},
		},
		"ignored beside roots": {
			files: map[string]string{servicecatalog.GeneratedPath: catalog, adminserve.DeclaredPath: "processes: ["},
			want:  []string{"forge.processes.yaml is ignored"}, line: 1, file: adminserve.DeclaredPath,
		},
		"does not decode": {
			files: map[string]string{adminserve.DeclaredPath: "processes:\n  - command: [admin-api]\n"},
			want:  []string{"serves no service"}, file: adminserve.DeclaredPath,
		},
		"unknown service and an unserved action": {
			files: map[string]string{adminserve.DeclaredPath: "processes:\n  - command: [web]\n    services: [web.v1.WebService]\n"},
			want: []string{
				`process "web" declares service web.v1.WebService, which no proto in this project defines`,
				"service billing.v1.BillingService declares admin actions, but no process in forge.processes.yaml serves it",
			},
			line: 0, file: adminserve.DeclaredPath,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.files == nil {
				tc.files = map[string]string{}
			}
			got := lintProcesses(t, tc.files)
			if len(got) != len(tc.want) {
				t.Fatalf("findings = %+v, want %d", got, len(tc.want))
			}
			msgs := ""
			for _, f := range got {
				msgs += f.Message + "\n"
				if f.Severity != SeverityError || !strings.Contains(f.Remediation, "api-admin") {
					t.Errorf("finding %+v: want an error pointing at the api-admin skill", f)
				}
			}
			for _, w := range tc.want {
				if !strings.Contains(msgs, w) {
					t.Errorf("findings:\n%s\nwant one containing %q", msgs, w)
				}
			}
			if len(got) > 0 && (got[0].Line != tc.line || got[0].File != tc.file) {
				t.Errorf("first finding at %s:%d, want %s:%d", got[0].File, got[0].Line, tc.file, tc.line)
			}
		})
	}
}
