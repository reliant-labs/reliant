package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// The project's generated config and middleware packages are emitted where
// config.GoLayoutFor puts them: internal/ for a project with neither package
// yet, pkg/ for a project that already holds forge's there. Each case runs the
// real emitters over a temp project, so a hard-coded path or import shows up as
// the wrong layout.

func layoutProject(t *testing.T, legacy bool) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/proj\n\ngo 1.24\n")
	if legacy {
		write("pkg/config/config_gen.go", "package config\n\ntype Config struct{}\n")
		write("pkg/middleware/middleware.go", "package middleware\n\nconst SessionCookieName = \"proj_session\"\n")
	}
	return dir
}

func layoutCases() []struct {
	name   string
	legacy bool
	cfgDir string
	mwDir  string
} {
	return []struct {
		name   string
		legacy bool
		cfgDir string
		mwDir  string
	}{
		{"new project", false, "internal/config", "internal/middleware"},
		{"legacy project", true, "pkg/config", "pkg/middleware"},
	}
}

func TestGoLayout_ConfigLoaderPath(t *testing.T) {
	for _, tc := range layoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := layoutProject(t, tc.legacy)
			if tc.legacy {
				// Replaced by the generator, as a pkg/ project's is.
				if err := os.Remove(filepath.Join(dir, "pkg", "config", "config_gen.go")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "pkg", "config", "doc.go"), []byte("package config\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := GenerateConfigLoader(DefaultConfigMessages(), dir, nil); err != nil {
				t.Fatalf("GenerateConfigLoader: %v", err)
			}
			gen := filepath.Join(dir, filepath.FromSlash(tc.cfgDir), "config_gen.go")
			if _, err := os.Stat(gen); err != nil {
				t.Fatalf("config_gen.go not at %s: %v", tc.cfgDir, err)
			}
			other := "pkg/config"
			if tc.legacy {
				other = "internal/config"
			}
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(other), "config_gen.go")); !os.IsNotExist(err) {
				t.Errorf("config_gen.go also written under %s (stat err %v)", other, err)
			}
		})
	}
}

func TestGoLayout_RootsGoPath(t *testing.T) {
	for _, tc := range layoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := layoutProject(t, tc.legacy)
			if got, want := rootsGoFile(dir), filepath.FromSlash(tc.cfgDir+"/roots_gen.go"); got != want {
				t.Errorf("rootsGoFile = %q, want %q", got, want)
			}
		})
	}
}

func TestGoLayout_ScaffoldImports(t *testing.T) {
	for _, tc := range layoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := layoutProject(t, tc.legacy)
			if err := GenerateGraphProviders("example.com/proj", "", dir, 0, true); err != nil {
				t.Fatalf("GenerateGraphProviders: %v", err)
			}
			providers, err := os.ReadFile(filepath.Join(dir, "internal", "app", "providers.go"))
			if err != nil {
				t.Fatal(err)
			}
			auth, err := os.ReadFile(filepath.Join(dir, "internal", "app", "auth.go"))
			if err != nil {
				t.Fatal(err)
			}
			for name, src := range map[string]string{"providers.go": string(providers), "auth.go": string(auth)} {
				if !strings.Contains(src, `"example.com/proj/`+tc.cfgDir+`"`) {
					t.Errorf("%s does not import example.com/proj/%s:\n%s", name, tc.cfgDir, src)
				}
			}
			if !strings.Contains(string(providers), `"example.com/proj/`+tc.mwDir+`"`) {
				t.Errorf("providers.go does not import example.com/proj/%s:\n%s", tc.mwDir, providers)
			}
			for _, banned := range []string{"/pkg/config\"", "/pkg/middleware\"", "/internal/config\"", "/internal/middleware\""} {
				want := strings.Contains(banned, tc.cfgDir) || strings.Contains(banned, tc.mwDir)
				if !want && (strings.Contains(string(providers), "proj"+banned) || strings.Contains(string(auth), "proj"+banned)) {
					t.Errorf("the other layout's import %s leaked into the scaffold", banned)
				}
			}
		})
	}
}

func TestGoLayout_LoginBrokerImports(t *testing.T) {
	for _, tc := range layoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := layoutProject(t, tc.legacy)
			if !tc.legacy {
				// The broker imports the middleware package only when it
				// declares the session cookie it sets.
				if err := os.MkdirAll(filepath.Join(dir, "internal", "middleware"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "internal", "middleware", "middleware.go"), []byte("package middleware\n\nconst SessionCookieName = \"proj_session\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := GenerateLoginBroker("example.com/proj", "proj", dir); err != nil {
				t.Fatalf("GenerateLoginBroker: %v", err)
			}
			src, err := os.ReadFile(filepath.Join(dir, "internal", "app", "login_broker.go"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`"example.com/proj/` + tc.cfgDir + `"`, `"example.com/proj/` + tc.mwDir + `"`} {
				if !strings.Contains(string(src), want) {
					t.Errorf("login_broker.go does not import %s", want)
				}
			}
		})
	}
}

func TestGoLayout_MCPToolPaths(t *testing.T) {
	svc := ServiceDef{Name: "OrdersService"}
	for _, tc := range []struct {
		l          config.GoLayout
		registry   string
		perService string
	}{
		{config.DefaultGoLayout(), "internal/middleware/mcp_tools.go", "internal/middleware/mcp_tools_orders_gen.go"},
		{config.LegacyGoLayout(), "pkg/middleware/mcp_tools.go", "pkg/middleware/mcp_tools_orders_gen.go"},
	} {
		if got := MCPToolsPath(tc.l); got != tc.registry {
			t.Errorf("MCPToolsPath(%+v) = %q, want %q", tc.l, got, tc.registry)
		}
		if got := MCPToolsServicePathFor(tc.l, svc); got != tc.perService {
			t.Errorf("MCPToolsServicePathFor(%+v) = %q, want %q", tc.l, got, tc.perService)
		}
	}
	if MCPToolsGenPath != MCPToolsPath(config.LegacyGoLayout()) {
		t.Errorf("the deprecated MCPToolsGenPath = %q must stay the legacy registry path", MCPToolsGenPath)
	}
}

func TestGoLayout_ServiceStubImports(t *testing.T) {
	for _, tc := range layoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := layoutProject(t, tc.legacy)
			if !tc.legacy {
				// A typed config makes service.go import the config package.
				if err := os.MkdirAll(filepath.Join(dir, "internal", "config"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "internal", "config", "config_gen.go"), []byte("package config\n\ntype Config struct{}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			data := mapServiceDefToTemplateData(ServiceDef{Name: "OrdersService", ModulePath: "example.com/proj"}, dir)
			if want := "example.com/proj/" + tc.cfgDir; data.ConfigImport != want {
				t.Errorf("ConfigImport = %q, want %q", data.ConfigImport, want)
			}
		})
	}
}
