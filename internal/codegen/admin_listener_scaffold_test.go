package codegen

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/connectmajor"
)

// internal/app/admin_listener.go is born with the project's first admin
// action, on the project's connect major, exactly once: a project with no
// action gets none, and a later run neither rewrites an edited copy nor
// resurrects a deleted one.
func TestGenerateGraphAdminListener(t *testing.T) {
	t.Parallel()
	admin := []ServiceDef{{Name: "OrderService", Package: "orders.v1", Methods: []Method{{Name: "RefundOrder", Admin: &MethodAdmin{Roles: []string{"billing"}}}}}}
	plain := []ServiceDef{{Name: "OrderService", Package: "orders.v1", Methods: []Method{{Name: "GetOrder"}}}}

	for name, tc := range map[string]struct {
		major  connectmajor.Major
		routes string
		chain  string
	}{
		"connect v1": {connectmajor.V1, "Routes: d.Routes,", "Chain: serverkit.ChainDeps{"},
		"connect v2": {connectmajor.V2, "RoutesV2: d.Routes,", "ChainV2: serverkit.ChainDepsV2{"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for f, c := range map[string]string{"go.mod": "module example.com/shop\n\ngo 1.24\n", "forge.yaml": "name: shop\n"} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			rel := filepath.Join(dir, "internal", "app", AdminListenerFile)

			if wrote, err := GenerateGraphAdminListener("example.com/shop", dir, plain, tc.major); err != nil || wrote {
				t.Fatalf("no admin action: wrote=%v err=%v", wrote, err)
			}
			if _, err := os.Stat(rel); !os.IsNotExist(err) {
				t.Fatalf("no admin action, yet %s exists (%v)", AdminListenerFile, err)
			}

			wrote, err := GenerateGraphAdminListener("example.com/shop", dir, admin, tc.major)
			if err != nil || !wrote {
				t.Fatalf("first admin action: wrote=%v err=%v", wrote, err)
			}
			src, err := os.ReadFile(rel)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.AllErrors); err != nil {
				t.Fatalf("%s does not parse: %v\n%s", AdminListenerFile, err, src)
			}
			for _, want := range []string{
				"func NewAdminListener(d AdminListenerDeps) (*AdminListener, error)",
				"Config: serverkit.AdminConfigFromEnv(),",
				tc.routes, tc.chain,
				`"example.com/shop/internal/middleware"`,
			} {
				if !strings.Contains(strings.Join(strings.Fields(string(src)), " "), want) {
					t.Errorf("%s lacks %q:\n%s", AdminListenerFile, want, src)
				}
			}

			if err := os.WriteFile(rel, []byte("package app // edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if wrote, err := GenerateGraphAdminListener("example.com/shop", dir, admin, tc.major); err != nil || wrote {
				t.Fatalf("second run: wrote=%v err=%v (the file is the project's)", wrote, err)
			}
			if err := os.Remove(rel); err != nil {
				t.Fatal(err)
			}
			if wrote, err := GenerateGraphAdminListener("example.com/shop", dir, admin, tc.major); err != nil || wrote {
				t.Fatalf("after deletion: wrote=%v err=%v (a deleted scaffold stays deleted)", wrote, err)
			}
		})
	}
}
